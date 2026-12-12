# Codegen API

Centralized service for generating, storing, and validating temporary single-use numeric codes.

<p align="center">
  <img src="https://img.shields.io/badge/Go-00ADD8?style=flat&logo=go&logoColor=white" alt="Go">
  <img src="https://img.shields.io/badge/Docker-2496ED?style=flat&logo=docker&logoColor=white" alt="Docker">
  <img src="https://img.shields.io/badge/MongoDB-47A248?style=flat&logo=mongodb&logoColor=white" alt="MongoDB">
  <img src="https://img.shields.io/badge/REST_API-005571?style=flat" alt="REST API">
</p>

## Overview

Codegen is a small infrastructure service that issues and validates temporary numeric codes. Multiple applications can share the same installation without sharing code space or credentials.

Isolation is enforced along two dimensions:

- `service` — the consuming application (for example `gavion`, `virtualstore`)
- `owner` — the user, device, session, or entity inside that application

The logical key of a code is `(service, owner)`. The consumer never sends `service` in code-related requests; the server derives it from the authenticated API key. This prevents one application from selecting another application’s namespace.

Codegen is not an end-user authentication system. It does not store passwords, profiles, or login sessions. The consuming application remains responsible for identity and business rules.

## Concepts

| Field | Role |
|---|---|
| `service` | Determined by the API key. Appears in responses. Not accepted in the body of `/codegen`. |
| `owner` | Stable identifier of the entity within the service. |
| `digits` | Exact number of digits in the generated code. Leading zeros are valid. |
| `expiration_seconds` | Optional TTL. Defaults to `default_expiration_seconds`. |
| `code` | Numeric value submitted for validation. Leading zeros are significant. |
| `api_key` | Service credential. Shown once on creation or rotation; only its SHA-256 hash is stored. |

Internal fields (not exposed):

- `attempts` / `max_attempts` — failed validation counter and limit
- `generation` — protects concurrent operations
- `consumed` — prevents double validation
- `expires_at` — absolute expiration timestamp

## HTTP API

All JSON responses use `Content-Type: application/json`. Unknown fields are rejected. Service routes require `Authorization: Bearer <SERVICE_API_KEY>`. Admin and metrics routes require `Authorization: Bearer <CODEGEN_ADMIN_TOKEN>`.

### Health

```http
GET /codegen
```

Public. Returns `{"status":"ok"}` (`200`) or `{"status":"unavailable"}` (`503`) when MongoDB is unreachable.

### Generate without storage

```http
POST /codegen/raw
```

```json
{"digits": 6}
```

```json
{"service":"gavion","code":"084291"}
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

At most one active code exists per `(service, owner)`. A new emission replaces the previous one and resets the attempt counter.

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

A correct code is consumed and can be validated only once. An incorrect code increments `attempts`; reaching `max_attempts` deletes the code. Expired, missing, consumed, or foreign-service codes return `valid: false`.

### Delete a code

```http
DELETE /codegen/{owner}
```

- `204` — deleted
- `404` — no code for that owner in the authenticated service
- `400` — invalid identifier

### Service administration

Admin routes use only `CODEGEN_ADMIN_TOKEN`.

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

The `api_key` is shown only once.

```http
GET /admin/services
```

Lists name, description, state, and timestamps. Never returns keys or hashes.

```http
POST /admin/services/{service}/rotate-key
```

Issues a new credential and invalidates the previous one immediately.

```http
DELETE /admin/services/{service}
```

Revokes the credential. Existing codes remain until consumed, deleted, or expired.

Service names must be lowercase slugs (letters, numbers, hyphens), 1–64 characters. The slug `legacy` is reserved for migrated records.

### Errors

```json
{"error": "message"}
```

| Status | Meaning |
|---|---|
| `400` | Invalid contract or field |
| `401` | Missing or invalid credential |
| `404` | Resource not found |
| `409` | Service already registered |
| `413` | Body exceeds configured limit |
| `500` | Cryptographic generation failure |
| `503` | Storage or authentication unavailable |

## Running with Docker Compose

The Compose stack starts MongoDB 8 with authentication, mandatory TLS, persistent volumes, and no published database port. Before MongoDB starts, the `mongo-tls-init` service runs [`scripts/generate-dev-mongo-tls.sh`](scripts/generate-dev-mongo-tls.sh) to create a local development CA and a server certificate with the required DNS/IP subject alternative names. The bootstrap service then creates the administrative user via MongoDB's localhost exception and provisions an application user with `readWrite` access to `codegen-codes` only.
The one-shot `mongo-bootstrap` service runs [`scripts/bootstrap-mongo.sh`](scripts/bootstrap-mongo.sh) to provision and verify those users. See [MongoDB user bootstrap](docs/mongodb-bootstrap.md) for its behavior and troubleshooting guidance.

These self-signed certificates are for local development only. For production, provide certificates issued by your organization's trusted CA and mount them into the MongoDB container instead. See [Local MongoDB TLS certificates](docs/development-tls.md) for certificate lifecycle and renewal instructions.

1. Copy the environment template:

```bash
cp .env.example .env
```

2. Generate independent secrets and replace every `replace-with-...` value:

```bash
openssl rand -hex 32
```

3. Start the stack:

```bash
docker compose up -d --build
```

API: `http://localhost:3060`  
MongoDB is reachable only on the internal Compose network.

Create the first service credential:

```bash
curl -X POST http://localhost:3060/admin/services \
  -H "Authorization: Bearer $CODEGEN_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"service":"gavion","description":"Identity API"}'
```

Store the returned `api_key` in a secret manager or environment variable of the consuming service. Do not commit it.

## Building and running locally

Requirements:

- Go 1.22+ (or the version declared in `go.mod`)
- A reachable MongoDB instance (TLS recommended for production)

```bash
cd src
go build -o codegen .
```

Set the required environment variables:

```bash
export MONGODB_URI="mongodb://user:pass@localhost:27017/codegen-codes?authSource=admin"
export CODEGEN_ADMIN_TOKEN="$(openssl rand -hex 32)"
export CODEGEN_ADDR=":3060"
```

Run:

```bash
./codegen
```

Or without a prior build:

```bash
go run .
```

### Tests

```bash
cd src
go test -race ./...
```

Unit tests use an in-memory store. Integration tests against a real MongoDB run when `CODEGEN_TEST_MONGODB_URI` is set. They exercise indexes, service isolation, and the `legacy` migration.

## Configuration

Limits are defined in `codegen.toml` (created automatically on first run in the platform configuration directory):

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

| Variable | Required | Purpose |
|---|---|---|
| `MONGODB_URI` | Yes | Authenticated MongoDB URI. Production should enable TLS and validate the CA. |
| `CODEGEN_ADMIN_TOKEN` | Yes | Administrative secret (≥ 32 characters). |
| `CODEGEN_ADDR` | No | HTTP listen address (default `:3060`). |
| `CODEGEN_CONFIG` | No | Alternate path to `codegen.toml`. |

Logs are structured JSON via `slog`. The Prometheus endpoint `GET /metrics` requires the admin token.

## Storage

Database: `codegen-codes`

**Collection `codes`**

One document per `(service, owner)`:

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

Indexes:

- Unique `{service: 1, owner: 1}`
- TTL on `{expires_at: 1}`

**Collection `services`**

One document per consumer. `_id` is the service slug. Only the SHA-256 of the API key is stored.

## Migration from the previous version

On first startup of the multi-service version, documents that lack a `service` field are migrated to `service: "legacy"`. The former `_id` becomes `owner`. The composite index is created after migration.

`CODEGEN_API_TOKEN` is no longer used for authentication. After deployment, create the `legacy` service with the admin token and configure the returned API key in any consumer that still needs to validate old codes. New applications should receive their own slugs and credentials. Do not delete the existing MongoDB volume during migration.

## Security

See [SECURITY.md](SECURITY.md) for the vulnerability reporting process.

Never commit `.env`, API keys, `CODEGEN_ADMIN_TOKEN`, MongoDB credentials, or private certificates.
