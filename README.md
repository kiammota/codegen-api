# Codegen API

A Go HTTP API for generating, retrieving, validating, and revoking temporary numeric codes. Each code belongs to one `owner` and is protected by a unique bearer token.

## Features

- Cryptographically secure numeric codes from 1 to 128 digits.
- Uniform digit selection using rejection sampling.
- A separate 256-bit opaque bearer token for every generated code.
- HTTP REST endpoints with bearer-token authentication.
- Configurable expiration in seconds, stored as an absolute `expires_at` timestamp.
- At most one active code per owner.
- MongoDB persistence for codes with a lifetime longer than three minutes.
- In-memory storage for codes with a lifetime of up to three minutes.
- Background expiration cleanup every second for both storage layers.
- MongoDB indexes for unique tokens, unique owners, and expiration queries.
- Constant-time comparison when validating codes.

## Storage behavior

The API uses the MongoDB database **`codegen-codes`** and the **`codes`** collection.

A persisted document contains:

```json
{
  "token": "opaque-bearer-token",
  "owner": "user-123",
  "code": "084291",
  "created_at": "2026-12-09T13:00:00Z",
  "expiration_seconds": 600,
  "expires_at": "2026-12-09T13:10:00Z"
}
```

Codes with `expiration_seconds` less than or equal to `180` are kept only in the API process memory. Codes with a longer lifetime are stored in MongoDB and survive API restarts. This keeps very short-lived codes away from database writes while retaining longer-lived records durably.

The cleanup worker runs once per second. It removes expired entries from the in-memory cache and executes a MongoDB `deleteMany` query for documents whose `expires_at` is less than or equal to the current time. An index on `expires_at` supports this query.

**Deployment note:** the three-minute memory tier is local to one API process. Run a single API instance when using this mode. Short-lived codes are lost if the API process restarts and are not shared between replicas. Longer-lived codes are stored in MongoDB.

## Requirements

- Go 1.26.2 or newer for local development.
- Docker and Docker Compose for the containerized setup.
- MongoDB for persistent storage.

## Run with Docker Compose

The Compose setup starts MongoDB and the API. MongoDB data is persisted in the `mongodb_data` volume.

```bash
docker compose up --build -d
```

The API listens on `http://localhost:3060`.

To stop the services:

```bash
docker compose down
```

To stop the services and delete the MongoDB data volume:

```bash
docker compose down -v
```

## Run locally

Start MongoDB separately, then run the API from the `src` directory:

```bash
cd src
go run .
```

Environment variables:

| Variable | Default | Description |
|---|---|---|
| `CODEGEN_ADDR` | `:3060` | HTTP listen address |
| `MONGODB_URI` | `mongodb://localhost:27017` | MongoDB connection URI |

PowerShell:

```powershell
$env:CODEGEN_ADDR = ":3060"
$env:MONGODB_URI = "mongodb://localhost:27017"
cd src
go run .
```

## API

The examples below use `http://localhost:3060` as the base URL.

### Health check

`GET /codegen`

Successful response (`200 OK`):

```json
{
  "status": "ok",
  "service": "codegen-api"
}
```

### Create a code

`POST /codegen`

Request:

```http
POST /codegen HTTP/1.1
Content-Type: application/json

{
  "owner": "user-123",
  "digits": 6,
  "expiration_seconds": 600
}
```

Successful response (`201 Created`):

```json
{
  "message": "code generated successfully",
  "owner": "user-123",
  "code": "084291",
  "token": "<64-character-hex-token>",
  "created_at": "2026-12-09T13:00:00Z",
  "expires_at": "2026-12-09T13:10:00Z",
  "expiration_seconds": 600
}
```

An owner can have only one active code. A request to create another code for an owner who already has one returns `409 Conflict`; the existing code is not replaced.

Validation rules:

| Field | Requirement |
|---|---|
| `owner` | Required, 1–4096 characters |
| `digits` | Required, integer from 1 to 128 |
| `expiration_seconds` | Required, positive integer; maximum supported value is approximately 292 years |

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
  "owner": "user-123",
  "code": "084291",
  "created_at": "2026-12-09T13:00:00Z",
  "expires_at": "2026-12-09T13:10:00Z",
  "expiration_seconds": 600
}
```

### Validate a code

`POST /code/validate`

Requires the bearer token and the submitted code in the JSON body:

```http
POST /code/validate HTTP/1.1
Authorization: Bearer <token>
Content-Type: application/json

{
  "code": "084291"
}
```

A matching code returns `200 OK` with `{"valid": true}`. A mismatch returns `200 OK` with `{"valid": false}`.

### Revoke a code

`DELETE /code/current`

Requires the bearer token. Successful revocation returns `204 No Content` and immediately invalidates the token.

## HTTP status codes

| Status | Meaning |
|---|---|
| `200 OK` | Retrieval, validation, or health check completed |
| `201 Created` | Code generated |
| `204 No Content` | Code revoked |
| `400 Bad Request` | Invalid JSON or request fields |
| `401 Unauthorized` | Missing, unknown, or expired bearer token |
| `404 Not Found` | Code was already removed before revocation completed |
| `409 Conflict` | The owner already has an active code |
| `503 Service Unavailable` | MongoDB or code storage is unavailable |

## Tests

Run the test suite from the `src` directory:

```bash
go test ./...
```

The unit and HTTP tests use the in-memory mode and do not require a running MongoDB instance.

## Security notes

Use HTTPS in deployments so bearer tokens and codes are not exposed in transit. Treat bearer tokens as secrets and never log the `Authorization` header. Add rate limiting before exposing the API publicly.
