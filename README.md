# Codegen API

A small HTTP API for generating, retrieving, validating, and revoking temporary numeric codes. Each generated code belongs to one `owner` and is protected by a unique bearer token returned at creation time.

## Features

- Cryptographically secure numeric codes from 1 to 128 digits.
- Uniform digit selection using rejection sampling (no modulo bias).
- A separate 256-bit opaque access token for every generated code.
- Bearer-token authentication for all operations after creation.
- Configurable expiration in seconds.
- At most one active code per owner.
- Automatic removal of expired records when they are accessed or when a new code is created.
- Concurrent-safe in-memory storage.
- Constant-time comparison when validating codes.

## Requirements

- Go 1.26.2 or newer.

## Run

```bash
go run .
```

The server listens on `:3060` by default. Set `CODEGEN_ADDR` to use another address:

```bash
CODEGEN_ADDR=127.0.0.1:8080 go run .
```

PowerShell:

```powershell
$env:CODEGEN_ADDR = "127.0.0.1:8080"
go run .
```

## API

The examples below use `http://localhost:3060` as the base URL.

### Create a code

`POST /codegen`

This is the only public endpoint. It creates a numeric code and returns the bearer token required by the other endpoints. The code itself is not included in this response.

Request:

```http
POST /codegen HTTP/1.1
Content-Type: application/json

{
  "owner": "user@example.com",
  "digits": 6,
  "expiration_seconds": 300
}
```

Successful response (`201 Created`):

```json
{
  "message": "code generated successfully",
  "owner": "user@example.com",
  "token": "<64-character-hex-token>",
  "created_at": "2026-12-08T13:00:00Z",
  "expiration_seconds": 300
}
```

`created_at` is an RFC 3339 timestamp. `expiration_seconds` is the lifetime measured from that timestamp. Store the token securely. It is a bearer credential: anyone who obtains it can retrieve, validate against, or revoke the associated code.

Validation rules:

| Field | Requirement |
|---|---|
| `owner` | Required, 1–4096 characters |
| `digits` | Required, integer from 1 to 128 |
| `expiration_seconds` | Required, positive integer (stored as an unsigned 64-bit integer) |

An owner can have only one active code. Creating another code for an owner with an active code returns `409 Conflict`. Once the existing code expires or is revoked, the owner can create another one.

### Retrieve the current code

`GET /code/current`

Requires the bearer token in the `Authorization` header:

```http
GET /code/current HTTP/1.1
Authorization: Bearer <token>
```

Successful response (`200 OK`):

```json
{
  "owner": "user@example.com",
  "code": "084291",
  "created_at": "2026-12-08T13:00:00Z",
  "expiration_seconds": 300
}
```

### Validate a code

`POST /code/validate`

Requires the same bearer token and the submitted code in the JSON body:

```http
POST /code/validate HTTP/1.1
Authorization: Bearer <token>
Content-Type: application/json

{
  "code": "084291"
}
```

Successful validation request (`200 OK`):

```json
{
  "valid": true
}
```

A mismatch also returns `200 OK`, with `"valid": false`. This distinguishes an invalid submitted code from an invalid or expired access token.

### Revoke a code

`DELETE /code/current`

Requires the bearer token:

```http
DELETE /code/current HTTP/1.1
Authorization: Bearer <token>
```

Successful revocation returns `204 No Content`. The token becomes unusable immediately after deletion.

## HTTP status codes

| Status | Meaning |
|---|---|
| `200 OK` | Retrieval or validation request completed |
| `201 Created` | Code generated |
| `204 No Content` | Code revoked |
| `400 Bad Request` | Invalid JSON or request fields |
| `401 Unauthorized` | Missing, unknown, or expired bearer token |
| `409 Conflict` | The owner already has an active code |
| `500 Internal Server Error` | A cryptographic operation failed |

## Project layout

```text
.
├── gateway/
│   ├── controllers.go  # In-memory code lifecycle and storage operations
│   ├── gateway.go      # Gateway state and initialization
│   ├── handlers.go     # HTTP handlers and bearer authentication
│   └── register.go    # Route registration and server startup
├── models/
│   ├── code.go        # Stored code model
│   └── code_generate.go # Request models
├── services/
│   ├── code.go        # Secure code generation and validation
│   └── token.go       # Bearer-token generation
├── main.go
└── README.md
```

## Storage and deployment notes

The current implementation stores codes and tokens in process memory. All records are lost when the process stops or restarts, and multiple server instances do not share state. This is intentional for a small, dependency-light deployment; use a shared persistent store if persistence or horizontal scaling is required.

Expired entries are removed lazily when a token is accessed or when a new code is created. There is no background cleanup worker.

Use HTTPS in deployments so bearer tokens and codes are not exposed in transit. Treat bearer tokens as secrets, avoid logging the `Authorization` header, and put rate limiting in front of the API before exposing it publicly. The API does not currently implement rate limiting, persistence, or distributed storage.

## Tests

Run the test suite with:

```bash
go test ./...
```
