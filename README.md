# Codegen API

Self-hosted service for generating, storing, and validating temporary single-use numeric codes.

![Go](https://img.shields.io/badge/Go-00ADD8?style=flat&logo=go&logoColor=white)
![MongoDB](https://img.shields.io/badge/MongoDB-47A248?style=flat&logo=mongodb&logoColor=white)
![Docker](https://img.shields.io/badge/Docker-2496ED?style=flat&logo=docker&logoColor=white)
![Nginx](https://img.shields.io/badge/Nginx-009639?style=flat&logo=nginx&logoColor=white)
![Prometheus](https://img.shields.io/badge/Prometheus-E6522C?style=flat&logo=prometheus&logoColor=white)

## Table of contents

- [Overview](#overview)
- [How it works](#how-it-works)
- [Quick start](#quick-start)
- [Credentials](#credentials)
- [API reference](#api-reference)
  - [Health](#health)
  - [Generate without storing](#generate-without-storing)
  - [Create or replace a code](#create-or-replace-a-code)
  - [Validate a code](#validate-a-code)
  - [Delete a code](#delete-a-code)
  - [Service administration](#service-administration)
  - [Errors](#errors)
- [Troubleshooting](#troubleshooting)
- [Configuration](#configuration)
- [Running in production](#running-in-production)
- [Local development](#local-development)
- [Storage](#storage)
- [Migrating from the previous version](#migrating-from-the-previous-version)
- [Security](#security)
- [Roadmap](#roadmap)
- [Project layout](#project-layout)
- [License](#license)

## Overview

Many applications need a short code to confirm something, such as an email address, a device, or a password reset. Codegen centralizes that logic in one service instead of reimplementing it in each application.

It does three things:

1. Generates a random numeric code for a given entity.
2. Stores it for a limited time.
3. Validates it once, then discards it.

The consuming application keeps control of user identity and of what the code unlocks. Codegen only answers whether a code is correct.

Features:

- Multiple applications share one installation without sharing codes or credentials.
- Codes are single-use and expire automatically.
- Failed validation attempts are limited per code.
- API keys are stored only as SHA-256 hashes.
- MongoDB runs with authentication and mandatory TLS in the bundled stack.
- Prometheus metrics and structured JSON logs.
- [OpenAPI specification](docs/openapi.yaml) and a [Bruno collection](bruno/).

## How it works

```mermaid
sequenceDiagram
    participant U as User
    participant A as Your application
    participant C as Codegen

    A->>C: POST /codegen {owner, digits}
    C-->>A: {code, expires_at}
    A->>U: deliver the code (email, SMS, ...)
    U->>A: submits the code
    A->>C: POST /codegen/validate {owner, code}
    C-->>A: {valid: true}
```

Two identifiers organize the data:

- `service` is the consuming application (for example `gavion` or `virtualstore`). It is never sent in code requests: the server derives it from the authenticated API key, so one application cannot access another's codes.
- `owner` is the entity inside that application the code belongs to: a user, device, or session.

The pair `(service, owner)` identifies a code. There is at most one active code per pair.

Codegen is not an authentication system. It stores no passwords, profiles, or sessions.

## Quick start

Requirements: Docker with Compose, `curl`, and optionally `jq`.

**1. Clone the repository**

```bash
git clone https://github.com/kiammota/codegen-api.git
cd codegen-api
```

**2. Create the `.env` file**

This does not overwrite an existing file:

```bash
[ -e .env ] || cp .env.example .env
```

**3. Fill in the secrets**

Every `replace-with-...` value must be replaced with a random secret. This command does it for all of them:

```bash
while grep -q 'replace-with-' .env; do
  sed -i "0,/replace-with-[^ ]*/s//$(openssl rand -hex 32)/" .env
done
chmod 600 .env
```

On macOS, use `sed -i ''` instead of `sed -i`.

**4. Start the stack**

```bash
docker compose up -d --build
curl http://localhost:3060/codegen
```

The health check should return `{"status":"ok"}`.

**5. Load the variables into your shell**

Docker Compose reads `.env` on its own, but your terminal does not. Without this step `$CODEGEN_ADMIN_TOKEN` is empty and admin requests return `401`:

```bash
set -a; source .env; set +a
echo "${#CODEGEN_ADMIN_TOKEN}"    # prints 64
```

**6. Create a service and get its API key**

```bash
export SERVICE_API_KEY=$(curl -s -X POST http://localhost:3060/admin/services \
  -H "Authorization: Bearer $CODEGEN_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"service":"gavion","description":"Identity API"}' | jq -r .api_key)

echo "${SERVICE_API_KEY:0:8}"     # prints cg_live_
```

The key is shown only once. Store it in the consuming application's secret manager or environment, and do not commit it. If the variable contains `null` or the response says `service already exists`, see [Troubleshooting](#troubleshooting).

**7. Create and validate a code**

```bash
curl -s -X POST http://localhost:3060/codegen \
  -H "Authorization: Bearer $SERVICE_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"owner":"user-1","digits":6,"expiration_seconds":300}'
```

```json
{"code":"084291","expires_at":"...","owner":"user-1","service":"gavion"}
```

```bash
curl -s -X POST http://localhost:3060/codegen/validate \
  -H "Authorization: Bearer $SERVICE_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"owner":"user-1","code":"084291"}'
```

```json
{"owner":"user-1","service":"gavion","valid":true}
```

Repeating the validation returns `"valid": false`, because the code was consumed.

## Credentials

There are two kinds of secrets, created in different ways.

| Secret | Created by | Used for |
|---|---|---|
| `CODEGEN_ADMIN_TOKEN`, `MONGO_ROOT_PASSWORD`, `CODEGEN_MONGO_PASSWORD` | You, once, with `openssl rand -hex 32` | Running the stack, and the `/admin/*` and `/metrics` routes |
| Service API key (`cg_live_...`) | The server, through `POST /admin/services` | One per consuming application, for the `/codegen/*` routes |

Which token each route accepts:

| Routes | Token |
|---|---|
| `GET /codegen` | None (public) |
| `POST /codegen`, `POST /codegen/raw`, `POST /codegen/validate`, `DELETE /codegen/{owner}` | Service API key |
| `/admin/*`, `GET /metrics` | `CODEGEN_ADMIN_TOKEN` |

Send the token as `Authorization: Bearer <token>`.

Variables in `.env`:

| Variable | Description |
|---|---|
| `CODEGEN_ADMIN_TOKEN` | Admin secret, at least 32 characters |
| `MONGO_ROOT_USERNAME`, `MONGO_ROOT_PASSWORD` | MongoDB administrator, used only during bootstrap |
| `CODEGEN_MONGO_USER`, `CODEGEN_MONGO_PASSWORD` | Application user with `readWrite` on `codegen-codes` only |
| `CODEGEN_ADDR` | API listen address (default `:3060`) |

## API reference

All responses are JSON. Unknown request fields are rejected. The full contract is in [`docs/openapi.yaml`](docs/openapi.yaml).

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `GET` | `/codegen` | None | Health check |
| `POST` | `/codegen/raw` | API key | Generate a code without storing it |
| `POST` | `/codegen` | API key | Create or replace a stored code |
| `POST` | `/codegen/validate` | API key | Validate and consume a code |
| `DELETE` | `/codegen/{owner}` | API key | Delete a code |
| `GET`, `POST` | `/admin/services` | Admin | List or create services |
| `POST` | `/admin/services/{service}/rotate-key` | Admin | Issue a new API key |
| `DELETE` | `/admin/services/{service}` | Admin | Revoke a service |
| `GET` | `/metrics` | Admin | Prometheus metrics |

### Health

```http
GET /codegen
```

Returns `{"status":"ok"}` (`200`), or `{"status":"unavailable"}` (`503`) when MongoDB is unreachable.

### Generate without storing

```http
POST /codegen/raw
```

```json
{"digits": 6}
```

```json
{"service": "gavion", "code": "084291"}
```

The code is not persisted and cannot be validated.

### Create or replace a code

```http
POST /codegen
```

```json
{
  "owner": "user-guid-123",
  "digits": 6,
  "expiration_seconds": 300
}
```

```json
{
  "service": "gavion",
  "owner": "user-guid-123",
  "code": "084291",
  "expires_at": "2026-12-11T20:05:00Z"
}
```

| Field | Description |
|---|---|
| `owner` | Stable identifier of the entity within the service |
| `digits` | Exact number of digits. Leading zeros are valid. Limits are set in [`codegen.toml`](#configuration) |
| `expiration_seconds` | Optional lifetime. Defaults to `default_expiration_seconds` |

Creating a code for an `owner` that already has one replaces it and resets the attempt counter.

### Validate a code

```http
POST /codegen/validate
```

```json
{"owner": "user-guid-123", "code": "084291"}
```

```json
{"service": "gavion", "owner": "user-guid-123", "valid": true}
```

- A correct code is consumed and can be validated only once.
- An incorrect code increments `attempts`. Reaching `max_attempts` deletes the code.
- Expired, missing, consumed, or foreign-service codes return `"valid": false`.

Send the code as a string (`"084291"`, not `84291`). Leading zeros are significant.

### Delete a code

```http
DELETE /codegen/{owner}
```

| Status | Meaning |
|---|---|
| `204` | Deleted |
| `404` | No code for that owner in the authenticated service |
| `400` | Invalid identifier |

### Service administration

These routes accept only `CODEGEN_ADMIN_TOKEN`.

```http
POST /admin/services
```

```json
{"service": "gavion", "description": "Identity API"}
```

```json
{
  "service": "gavion",
  "description": "Identity API",
  "active": true,
  "api_key": "cg_live_<secret>",
  "created_at": "2026-12-11T20:00:00Z"
}
```

Service names are lowercase slugs (letters, numbers, hyphens), 1 to 64 characters. The slug `legacy` is reserved for [migrated records](#migrating-from-the-previous-version).

| Request | Behavior |
|---|---|
| `GET /admin/services` | Lists name, description, state, and timestamps. Never returns keys or hashes |
| `POST /admin/services/{service}/rotate-key` | Issues a new key. The previous key stops working immediately |
| `DELETE /admin/services/{service}` | Revokes the credential. Existing codes remain until consumed, deleted, or expired |

### Errors

```json
{"error": "message"}
```

| Status | Meaning |
|---|---|
| `400` | Invalid request or field |
| `401` | Missing or invalid credential |
| `404` | Resource not found |
| `409` | Service already registered |
| `413` | Body exceeds the configured limit |
| `429` | Rate limit exceeded (when using the [edge proxy](#running-in-production)) |
| `500` | Cryptographic generation failure |
| `503` | Storage or authentication unavailable |

## Troubleshooting

### `401 unauthorized`

The message is intentionally generic. Check the following:

| Cause | How to check | Fix |
|---|---|---|
| Variable is empty in the shell | `echo "${#SERVICE_API_KEY}"` prints `0` | Run `set -a; source .env; set +a`, or export the key |
| Wrong token for the route | See [Credentials](#credentials) | Admin routes need the admin token; code routes need the API key |
| Key rotated or service revoked | `GET /admin/services` shows `active: false`, or the key predates a rotation | Run `rotate-key` and update the consumer |
| Malformed header | Missing `Bearer ` prefix, quotes, or trailing newline | Use exactly `Authorization: Bearer <token>` |
| Container has a different admin token | Compare as shown below | `docker compose up -d --force-recreate codegen-api` |
| A proxy drops the header | The request works directly on port 3060 | Forward `Authorization` in the proxy |

Compare the container's admin token with the one in your shell without printing it:

```bash
docker exec codegen-api printenv CODEGEN_ADMIN_TOKEN | awk '{print length($0), substr($0,1,6)}'
echo "${#CODEGEN_ADMIN_TOKEN} ${CODEGEN_ADMIN_TOKEN:0:6}"
```

### `409 service already exists`

The service is already registered and its key cannot be displayed again. Issue a new one:

```bash
export SERVICE_API_KEY=$(curl -s -X POST http://localhost:3060/admin/services/gavion/rotate-key \
  -H "Authorization: Bearer $CODEGEN_ADMIN_TOKEN" | jq -r .api_key)
```

### The key variable contains `null`

`jq` prints `null` when the response is an error. Run the request without `jq` to see the message.

### `valid: false` for a code that seems correct

The code may have expired, may already have been used, may have been replaced by a newer code for the same `owner`, may have reached the attempt limit, or may have been sent as a number instead of a string.

### Lost or overwritten `.env`

Running containers keep the values they started with:

```bash
docker inspect codegen-api --format '{{range .Config.Env}}{{println .}}{{end}}' | grep -E '^(CODEGEN|MONGO)'
```

Avoid `docker compose down -v`. It deletes the database volume, and the MongoDB users were created with the previous passwords.

## Configuration

### Environment variables

| Variable | Required | Purpose |
|---|---|---|
| `MONGODB_URI` | Yes | Authenticated MongoDB URI. Production must use TLS and validate the CA. Set automatically by Docker Compose |
| `CODEGEN_ADMIN_TOKEN` | Yes | Administrative secret, at least 32 characters |
| `CODEGEN_ADDR` | No | HTTP listen address (default `:3060`) |
| `CODEGEN_CONFIG` | No | Alternate path to `codegen.toml` |

### Limits

Limits are defined in `codegen.toml`, created automatically on first run in the platform configuration directory (the `codegen_config` volume in Docker):

```toml
[limits]
min_digits = 6
max_digits = 128
max_owner_length = 4096
max_attempts = 5
default_expiration_seconds = 300
max_expiration_seconds = 2592000
max_body_bytes = 1048576
```

### Observability

- Logs are structured JSON (`slog`) written to stdout.
- `GET /metrics` exposes Prometheus metrics and requires the admin token.
- `GET /codegen` is the health check used by the container.

## Running in production

The Compose stack starts MongoDB with authentication and mandatory TLS, without publishing its port. The API listens only on `127.0.0.1:3060`.

For a public deployment:

1. Replace the bundled self-signed MongoDB certificates with certificates from a trusted CA. The bundled ones are for development only.
2. Enable the `edge` profile, which runs nginx with an HTTP to HTTPS redirect, TLS 1.2 and 1.3, a 1 MB body limit, and rate limiting (10 requests per second per IP, burst of 20, `429` when exceeded). Place `fullchain.pem` and `privkey.pem` in `deploy/nginx/certs/`, then run:

   ```bash
   docker compose --profile edge up -d
   ```

3. Keep the admin token and service API keys in a secret manager, not in the repository.
4. Restrict `/admin/*` and `/metrics` to trusted networks.

## Local development

Requirements: the Go version declared in [`src/go.mod`](src/go.mod) and a reachable MongoDB instance (TLS recommended).

```bash
cd src
go build -o codegen .
```

```bash
export MONGODB_URI="mongodb://user:pass@localhost:27017/codegen-codes?authSource=admin"
export CODEGEN_ADMIN_TOKEN="$(openssl rand -hex 32)"
export CODEGEN_ADDR=":3060"
./codegen
```

Or without a prior build, `go run .`.

### Tests

```bash
cd src
go test -race ./...
```

Unit tests use an in-memory store. Integration tests run against a real MongoDB when `CODEGEN_TEST_MONGODB_URI` is set. They cover indexes, service isolation, and the `legacy` migration.

## Storage

Database: `codegen-codes`.

**Collection `codes`**: one document per `(service, owner)`.

```javascript
{
  service: "gavion",
  owner: "user-guid-123",
  code: "084291",
  expires_at: ISODate("..."),
  attempts: 0,
  generation: "...",
  consumed: false
}
```

| Field | Purpose |
|---|---|
| `attempts` | Failed validations so far, limited by `max_attempts` |
| `generation` | Protects concurrent operations |
| `consumed` | Prevents a second validation |
| `expires_at` | Absolute expiration timestamp |

Indexes: unique `{service: 1, owner: 1}`, and a TTL index on `{expires_at: 1}` so MongoDB removes expired codes.

**Collection `services`**: one document per consumer. `_id` is the service slug. Only the SHA-256 of the API key is stored.

## Migrating from the previous version

On first startup of the multi-service version, documents without a `service` field are migrated to `service: "legacy"`. The former `_id` becomes `owner`, and the composite index is created afterwards.

`CODEGEN_API_TOKEN` is no longer used for authentication. After deployment:

1. Create the `legacy` service with the admin token.
2. Configure the returned API key in any consumer that still validates old codes.
3. Give new applications their own slugs and credentials.

Do not delete the existing MongoDB volume during migration.

## Security

- The `service` is derived from the API key, never from the request body.
- API keys are shown once and stored only as SHA-256 hashes.
- Rotating a key invalidates the previous one immediately.
- Failed validations are counted per code, and reaching the limit deletes it.
- MongoDB requires authentication and TLS, and the application user can access only `codegen-codes`.
- Never commit `.env`, API keys, `CODEGEN_ADMIN_TOKEN`, MongoDB credentials, or private certificates.

To report a vulnerability, see [SECURITY.md](SECURITY.md).

## Roadmap

Planned, and subject to change:

- Delivery endpoints that generate a code and send it by email, SMS, or WhatsApp, returning only whether it was sent.
- `codegenctl`, a command-line tool for `.env` setup, environment diagnostics, and service key management.
- Storing a keyed hash of each code instead of its plain value.

## Project layout

```text
.
├── src/                  Go service
├── docs/openapi.yaml     OpenAPI specification
├── bruno/                Bruno request collection
├── deploy/nginx/         Optional TLS and rate-limiting proxy
├── .github/workflows/    CI pipeline
├── docker-compose.yml    MongoDB, API, and optional edge proxy
├── Dockerfile
├── .env.example          Template for secrets
└── SECURITY.md
```

## License

Released under the [GPL-2.0 License](LICENSE).
