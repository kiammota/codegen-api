# Email Delivery

Codegen API sends plain-text verification codes through an operator-configured SMTP server. It does not act as an email provider, manage bounce webhooks, or accept arbitrary message bodies through the HTTP API.

## How it works

1. A consuming service calls `POST /codegen/send/email` with `owner`, `to`, `digits`, `template`, optional `locale`, and `variables`.
2. Codegen resolves the template for the authenticated `service` from disk (`CODEGEN_TEMPLATES_DIR/<service>.yaml`).
3. Codegen generates a numeric code, renders the subject and plain-text body, checks the per-owner cooldown and per-recipient hourly cap, stores the code, and sends the message over SMTP.
4. On `200 OK`, Codegen returns `sent: true` and `expires_at` without returning the code. `sent: true` means the SMTP server accepted the message for delivery, not that it reached the recipient's inbox.
5. If SMTP delivery fails (`502 Bad Gateway`), Codegen deletes the stored code (only if its generation still matches) and releases the owner cooldown so the caller can retry.
6. The end user submits the code to the consuming service, which verifies it via `POST /codegen/validate`.

## SMTP provider configuration

SMTP settings are configured via environment variables (in `.env` for Docker Compose), never in `codegen.toml`.

| Variable | Default | Notes |
| --- | --- | --- |
| `CODEGEN_SMTP_HOST` | unset | Required to enable email delivery. If unset, `POST /codegen/send/email` returns `503`. |
| `CODEGEN_SMTP_PORT` | `587` | Standard ports: `587` (`starttls`), `465` (`tls`), `25` or `1025` (`none`). |
| `CODEGEN_SMTP_SECURITY` | `starttls` | `starttls` (explicit TLS), `tls` (implicit TLS/SMTPS), or `none` (unencrypted, local/trusted relay only). |
| `CODEGEN_SMTP_USERNAME` | unset | Optional SMTP auth username. Must be paired with `CODEGEN_SMTP_PASSWORD` and cannot be used with `none`. |
| `CODEGEN_SMTP_PASSWORD` | unset | Optional SMTP auth password. |
| `CODEGEN_SMTP_FROM_ADDRESS` | unset | Required when `CODEGEN_SMTP_HOST` is set. Plain address only (display name comes from the template `from_name`). |
| `CODEGEN_SMTP_TIMEOUT_SECONDS` | `5` | Maximum `8`. Keeps SMTP attempts inside the HTTP server's 10-second `WriteTimeout`. |

Certificate verification is always enforced for `starttls` and `tls`. The container image includes system CA certificates.

### Provider examples

**Resend**

```env
CODEGEN_SMTP_HOST=smtp.resend.com
CODEGEN_SMTP_PORT=465
CODEGEN_SMTP_SECURITY=tls
CODEGEN_SMTP_USERNAME=resend
CODEGEN_SMTP_PASSWORD=re_your_api_key
CODEGEN_SMTP_FROM_ADDRESS=no-reply@yourdomain.com
```

**Amazon SES**

```env
CODEGEN_SMTP_HOST=email-smtp.us-east-1.amazonaws.com
CODEGEN_SMTP_PORT=587
CODEGEN_SMTP_SECURITY=starttls
CODEGEN_SMTP_USERNAME=your_ses_smtp_username
CODEGEN_SMTP_PASSWORD=your_ses_smtp_password
CODEGEN_SMTP_FROM_ADDRESS=no-reply@yourdomain.com
```

**Mailgun**

```env
CODEGEN_SMTP_HOST=smtp.mailgun.org
CODEGEN_SMTP_PORT=587
CODEGEN_SMTP_SECURITY=starttls
CODEGEN_SMTP_USERNAME=postmaster@mg.yourdomain.com
CODEGEN_SMTP_PASSWORD=your_mailgun_smtp_password
CODEGEN_SMTP_FROM_ADDRESS=no-reply@mg.yourdomain.com
```

**Local Postfix relay (same host or internal network without TLS)**

```env
CODEGEN_SMTP_HOST=127.0.0.1
CODEGEN_SMTP_PORT=25
CODEGEN_SMTP_SECURITY=none
CODEGEN_SMTP_FROM_ADDRESS=no-reply@yourdomain.com
```

## Domain authentication (SPF, DKIM, DMARC)

Before sending production traffic, configure DNS records for the domain used in `CODEGEN_SMTP_FROM_ADDRESS` with your email provider:

- **SPF**: authorize your SMTP provider's sending IPs in your domain's `TXT` record.
- **DKIM**: publish the provider's DKIM public key records so outgoing messages are cryptographically signed.
- **DMARC**: publish a `_dmarc` `TXT` policy (for example `v=DMARC1; p=quarantine;`) aligned with your `From` domain.

Without SPF, DKIM, and DMARC, verification emails are likely to be throttled or routed to spam.

## Templates

Templates live on disk in `CODEGEN_TEMPLATES_DIR` (`/etc/codegen/templates` in Docker Compose, mounted read-only from `./templates`).

- One file per service, named `<service>.yaml` or `<service>.yml`.
- Files must be world-readable (`chmod 644 templates/*.yaml`) because the container runs as non-root `appuser`.
- `templates/example.yaml.dist` and dotfiles are ignored by the loader.
- Changes require restarting `codegen-api` (`docker compose restart codegen-api`), as templates are validated and compiled at startup.

### Schema and limits

```yaml
service: gavion
default_locale: pt-BR

templates:
  login:
    variables: [name]
    email:
      pt-BR:
        from_name: Gavion
        subject: Seu código de acesso
        text: |-
          Olá {{.name}},

          Seu código é {{.code}}.
          Ele expira em {{.expires_in_minutes}} minutos.

          Se você não solicitou, ignore esta mensagem.
```

- Unknown fields (including `sms` or `whatsapp`) are rejected at startup.
- **Reserved variables** (supplied automatically, cannot be declared): `code`, `expires_in_minutes` (rounded up), `expires_at` (RFC 3339 UTC), and `service`.
- **Locale resolution**: exact match on `locale` if provided, otherwise `default_locale`, else `400`.
- **Rendering limits**: `from_name` up to 100 characters (single line), `subject` up to 200 characters (single line), `text` up to 10,000 characters and must include `{{.code}}`, request `variables` up to 20 keys and 256 characters per value without control characters.

## Rate limiting

Configure limits under `[limits]` in `codegen.toml`:

- `send_cooldown_seconds` (default `60`): minimum interval between sends for the same `(service, owner, email)`.
- `send_max_per_recipient_per_hour` (default `5`): maximum sends per `(service, recipient)` per UTC hour. Recipient addresses are stored as SHA-256 hashes, never in plaintext.

Rate-limited requests return `429 Too Many Requests` with a `Retry-After` header and `retry_after_seconds` in the JSON body, and never overwrite an active code.

## Validating configuration (`check`)

Run `check` before deploying or after editing templates to validate `codegen.toml`, all template files, and SMTP environment variables without starting the server or connecting to MongoDB:

```bash
docker compose run --rm --no-deps codegen-api ./codegen-api check
```

## Troubleshooting

- **`503 email delivery not configured`**: `CODEGEN_SMTP_HOST` is empty or unset.
- **`404 template not found`**: `CODEGEN_TEMPLATES_DIR` is unset, `<service>.yaml` is missing, or the `template` name does not exist in that file.
- **`429` rate limit**: wait for `Retry-After` seconds, or adjust `send_cooldown_seconds` / `send_max_per_recipient_per_hour` in `codegen.toml`.
- **`502 email delivery failed`**: the SMTP server rejected the message or timed out. Check `docker compose logs codegen-api` for the underlying SMTP error (logged with masked recipient address and without the code).
- **Startup fails on template load**: ensure `templates/<service>.yaml` has `0644` permissions (`chmod 644 templates/*.yaml`) and passes `./codegen-api check`.
