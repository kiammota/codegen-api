# Codegen API

A lightweight, standalone microservice for generating, storing, and validating temporary numeric codes.

<p align="center">
  <img src="https://img.shields.io/badge/Go-00ADD8?style=flat&logo=go&logoColor=white" alt="Go">
  <img src="https://img.shields.io/badge/Docker-2496ED?style=flat&logo=docker&logoColor=white" alt="Docker">
  <img src="https://img.shields.io/badge/MongoDB-47A248?style=flat&logo=mongodb&logoColor=white" alt="MongoDB">
  <img src="https://img.shields.io/badge/REST_API-005571?style=flat" alt="REST API">
</p>

## Overview

Codegen is a small, independent infrastructure service built with **Go** and **MongoDB**. It centralizes the generation, storage, expiration, and validation of temporary numeric codes so that multiple applications can reuse the same logic without duplicating it.

Typical consumers include authentication systems, password recovery flows, email verification, transaction confirmation, and invitation systems.

The service does **not** manage users, send emails or SMS, or implement authentication flows. It only provides the underlying code generation and validation mechanism.

### Key features

- **Owner-based storage** — one active code per owner
- **Automatic expiration** — MongoDB TTL indexes handle cleanup of expired documents
- **Single-use validation** — successfully validated codes are atomically consumed
- **Attempt protection** — failed validations are counted; the code is removed after the configured limit
- **Code replacement** — generating a new code for an owner automatically replaces the previous one
- **Raw generation** — generate codes without storing them
- **API authentication** — Bearer-token protection on all endpoints except the health check
- **Configurable limits** — code length, expiration, owner size, validation attempts, and request body size

## Architecture

Codegen follows a simple service-oriented design:

```text
                 Applications / Services
                          |
                          | HTTP + Bearer Token
                          v
                 +-------------------+
                 |     Codegen API   |
                 |                   |
                 |   Authentication  |
                 |   HTTP Handlers   |
                 |   Code Generation |
                 |   Validation      |
                 +---------+---------+
                           |
                           | MongoDB Driver
                           v
                 +-------------------+
                 |     MongoDB       |
                 |                   |
                 |  Database:        |
                 |  codegen-codes    |
                 |                   |
                 |  Collection:      |
                 |  codes            |
                 +-------------------+
```

The service is intentionally independent of its consumers. Any authorized application can request code generation or validation through the same HTTP interface.

### What is an owner?

An `owner` is an identifier provided by the consuming application. It associates a code with a specific resource and does not have to represent a user.

| Owner                      | Possible use              |
|----------------------------|---------------------------|
| `user:123`                 | User verification         |
| `email:user@example.com`   | Email verification        |
| `order:456`                | Order confirmation        |
| `password-reset:123`       | Password recovery         |
| `transaction:789`          | Transaction authorization |

Rules:

- Each owner can have **only one active code** at a time.
- Generating a new code for the same owner **replaces** the previous one.
- Different owners maintain independent codes concurrently.
- Prefer namespaced identifiers when multiple workflows share the same service instance.

### Code lifecycle

1. **Generation** — an application requests a code for an owner.
2. **Storage** — Codegen generates the numeric code and stores it in MongoDB with an expiration timestamp.
3. **Replacement** — if the owner already has an active code, it is replaced.
4. **Validation** — the application submits owner + code for verification.
5. **Consumption** — a successful validation atomically removes the code (prevents reuse).
6. **Expiration** — expired codes are rejected during validation and later removed by the MongoDB TTL index.

Failed validations increment an attempt counter. When `max_attempts` is reached, the code is deleted.

Raw codes follow a separate path: they are generated and returned immediately, without persistence or validation lifecycle.

## Getting started

### Requirements

- Docker and Docker Compose, **or**
- Go and a running MongoDB instance

### Docker Compose (recommended)

The recommended deployment runs the API and MongoDB together.

1. Copy the example environment file:

```bash
cp .env.example .env
```

2. Set `CODEGEN_API_TOKEN` to a randomly generated secret of at least 32 bytes:

```bash
openssl rand -hex 32
```

3. Start the services:

```bash
docker compose up --build -d
```

The API becomes available at:

```text
http://127.0.0.1:3060
```

The host port is bound to **loopback only**. For remote access, place the service on a private network and expose it through a gateway or reverse proxy with TLS.

Useful commands:

```bash
docker compose logs -f    # follow logs
docker compose ps         # check status
docker compose down       # stop and remove containers
```

### Running without Docker

With an existing MongoDB instance:

```bash
cd src
export CODEGEN_API_TOKEN="your-random-secret"
export MONGODB_URI="mongodb://localhost:27017"
go run .
```

## Environment variables

| Variable            | Default                      | Description                                |
|---------------------|------------------------------|--------------------------------------------|
| `CODEGEN_ADDR`      | `:3060`                      | HTTP bind address                          |
| `CODEGEN_API_TOKEN` | *(required)*                 | Bearer authentication token (≥ 32 bytes)   |
| `MONGODB_URI`       | `mongodb://localhost:27017`  | MongoDB connection URI                     |
| `CODEGEN_CONFIG`    | System config directory      | Optional path to a custom TOML config file |

## Configuration

On first startup, Codegen creates `codegen.toml` in the operating system’s configuration directory:

| Platform | Default location                                      |
|----------|-------------------------------------------------------|
| Linux    | `~/.config/codegen.toml` (or `$XDG_CONFIG_HOME`)      |
| Windows  | `%AppData%\codegen.toml`                              |
| macOS    | `~/Library/Application Support/codegen.toml`          |

Example configuration:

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

Invalid values or unknown keys prevent the service from starting.

The HTTP bind address and API token are configured **exclusively** through environment variables.

## API reference

All endpoints except `GET /codegen` require authentication:

```http
Authorization: Bearer <CODEGEN_API_TOKEN>
```

| Method   | Endpoint             | Description                          |
|----------|----------------------|--------------------------------------|
| `GET`    | `/codegen`           | Health check                         |
| `POST`   | `/codegen`           | Generate or replace an owner’s code  |
| `POST`   | `/codegen/raw`       | Generate a code without persistence  |
| `POST`   | `/codegen/validate`  | Validate and consume a code          |
| `DELETE` | `/codegen/{owner}`   | Delete an owner’s active code        |

### Generate a code

`POST /codegen`

**Request body**

```json
{
  "owner": "user:123",
  "digits": 6,
  "expiration_seconds": 300
}
```

| Field                 | Required | Description                                      |
|-----------------------|----------|--------------------------------------------------|
| `owner`               | Yes      | Owner identifier                                 |
| `digits`              | Yes      | Number of digits (within configured limits)      |
| `expiration_seconds`  | No       | TTL in seconds (defaults to `default_expiration_seconds`) |

**Response** — `201 Created`

```json
{
  "owner": "user:123",
  "code": "084291",
  "expires_at": "..."
}
```

### Generate a raw code

`POST /codegen/raw`

**Request body**

```json
{
  "digits": 6
}
```

**Response** — `200 OK`

```json
{
  "code": "084291"
}
```

Raw codes are not stored, not associated with an owner, and not subject to the validation lifecycle.

### Validate a code

`POST /codegen/validate`

**Request body**

```json
{
  "owner": "user:123",
  "code": "084291"
}
```

**Response** — always `200 OK`

Success:

```json
{
  "valid": true
}
```

Invalid, expired, nonexistent, or already consumed:

```json
{
  "valid": false
}
```

A successful validation **consumes** the code immediately (atomic delete).

### Delete a code

`DELETE /codegen/{owner}`

| Status            | Meaning                          |
|-------------------|----------------------------------|
| `204 No Content`  | Code successfully deleted        |
| `404 Not Found`   | No active code for that owner    |

## Storage

| Property            | Value               |
|---------------------|---------------------|
| Database            | `codegen-codes`     |
| Collection          | `codes`             |
| Document identifier | `_id = owner`       |
| Expiration          | MongoDB TTL index   |

Each owner maps to a single document containing:

- the active code
- expiration timestamp
- failed validation attempt counter

Validation checks the expiration timestamp independently of the TTL cleanup process.

## Responses and errors

| Status | Meaning                                       |
|--------|-----------------------------------------------|
| `200`  | Health check or validation response           |
| `201`  | Code successfully generated                   |
| `204`  | Code successfully deleted                     |
| `400`  | Invalid request or configured limit exceeded  |
| `401`  | Missing or invalid authentication token       |
| `404`  | No active code for the requested owner        |
| `413`  | Request body exceeds the configured limit     |
| `503`  | MongoDB unavailable                           |

## Testing

```bash
cd src
go test ./...
```

Unit tests use an in-memory storage implementation and do not require MongoDB. They cover application logic but do not replace integration tests against a real MongoDB instance.

A Bruno collection is included for HTTP endpoint testing. Set its `apiToken` environment variable to the same secret configured in `CODEGEN_API_TOKEN`.

## Security

Built-in protections:

- Cryptographically secure numeric code generation
- Bearer-token authentication
- Atomic, single-use validation
- Configurable failed-attempt limits
- Strict request validation and body size limits
- Expiration checks + TTL cleanup
- Loopback-only host port binding in the default Compose configuration

**Production recommendations**

- Keep the service on a private network
- Protect service-to-service communication
- Configure MongoDB authentication and TLS
- Enforce additional rate limiting at the gateway (especially on generation and validation endpoints)

---

**Codegen API** — A small, independent building block for temporary numeric code management.
