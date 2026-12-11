# Security Policy

## Supported Versions

Security updates are applied to the current main branch. Users are expected to run the latest released version.

| Version | Supported          |
|---------|--------------------|
| main    | :white_check_mark: |
| < main  | :x:                |

## Reporting a Vulnerability

If you discover a security vulnerability in Codegen, please report it privately.

**Do not** open a public issue.

Send an email to:

**kiammota.contato@gmail.com**

Use the following subject format:

```text
Codegen - <short description of the issue>
```

Example:

```text
Codegen - Authentication bypass on /codegen/validate
```

Please include:

- A clear description of the vulnerability
- Steps to reproduce
- Potential impact
- Any suggested mitigations (optional)

We will acknowledge receipt as soon as possible and work with you to understand and address the issue. Please allow reasonable time for analysis and remediation before any public disclosure.

## Security Features

Codegen includes the following built-in protections:

- **Cryptographically secure code generation**
  Numeric codes are generated using a cryptographically secure random source.

- **Bearer-token authentication**
  All endpoints except the health check require a valid `Authorization: Bearer <token>` header. The token must be at least 32 bytes.

- **Atomic validation state transitions**
  A single MongoDB document update either marks a matching code as consumed or increments the failed-attempt counter. A generation identifier prevents cleanup from deleting a replacement code.

- **Failed-attempt limits**
  Each stored code tracks failed validation attempts. Once the configured `max_attempts` is reached, the code is removed.

- **Strict input validation**
  Request bodies, owner length, code length, and expiration values are validated against configured limits. Oversized bodies are rejected (`413`).

- **Expiration handling**
  Codes carry an expiration timestamp. Validation rejects expired codes. MongoDB TTL indexes provide automatic cleanup of expired documents.

- **Minimal attack surface**
  The service does not manage users, sessions, or messaging. It only handles temporary numeric codes.

- **MongoDB authentication and TLS**
  The Docker Compose deployment enables MongoDB authentication, requires TLS, and gives the API a dedicated `readWrite` user limited to its database.

- **Structured observability**
  JSON request logs and a token-protected Prometheus-compatible `/metrics` endpoint expose request status and latency without using raw owner paths as metric labels.

- **Default network binding**
  The Docker Compose configuration binds the HTTP port to loopback only (`127.0.0.1`) and does not publish MongoDB's port.

## Deployment Recommendations

For production use:

1. **Network isolation**
   Run Codegen on a private network. Do not expose it directly to the public internet.

2. **TLS termination**
   Place a reverse proxy or API gateway in front of the service and terminate TLS there.

3. **Strong API token**
   Generate `CODEGEN_API_TOKEN` with a cryptographically secure source (minimum 32 bytes). Rotate it periodically.

4. **MongoDB security**
   - Keep authentication enabled and require TLS for client connections
   - Restrict network access to the database
   - Use a least-privilege application account, not the administrative account
   - Back up the database and its private CA material

5. **Rate limiting**
   Apply rate limiting at the gateway, especially on:
   - `POST /codegen` (generation)
   - `POST /codegen/validate` (validation)

6. **Logging and monitoring**
   Collect JSON logs and scrape the token-protected `/metrics` endpoint. Monitor HTTP status rates, request latency, and authentication failures at the gateway.

7. **Configuration hygiene**
   Keep `codegen.toml` and environment variables under access control. Avoid committing secrets to version control.

## Out of Scope

Codegen deliberately does **not** provide:

- User or identity management
- Email / SMS delivery
- Session or token management beyond the temporary numeric codes
- Application-level rate limiting (this should be handled by the gateway or client applications)
- Multi-tenancy isolation beyond the owner identifier

Consuming applications remain responsible for:

- Mapping owners to real resources securely
- Protecting the API token
- Implementing higher-level abuse controls
- Handling delivery of codes to end users

## Responsibility Model

| Component              | Responsibility                                      |
|------------------------|-----------------------------------------------------|
| Codegen                | Secure generation, storage, expiration, and validation of temporary codes |
| MongoDB                | Data persistence and TTL-based cleanup              |
| Deploying organization | Network security, TLS, token management, rate limiting, monitoring |
| Consuming applications | Correct use of owners, secure handling of returned codes, higher-level business logic |

## Contact

For security-related questions or vulnerability reports, contact:

**kiammota.contato@gmail.com**

Subject format:

```text
Codegen - <subject>
```

Public issues and pull requests should not contain sensitive vulnerability details.
