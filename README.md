# Codegen API

A Go service for generating and validating temporary numeric codes associated with an owner.

- One active code per owner; generating another replaces the previous code.
- MongoDB persistence (`codegen-codes.codes`), with one document per owner.
- Atomic, single-use validation and automatic expiration through a TTL index.
- Failed validations are counted against the active code; it is removed after `max_attempts` failures.
- Configurable minimum and maximum code length, expiration, and request limits.
- Bearer-token authentication for all endpoints except the health check.

## Run with Docker Compose

```bash
cp .env.example .env
# Set CODEGEN_API_TOKEN to a random secret (at least 32 characters).
docker compose up --build -d
```

The API is available at `http://127.0.0.1:3060`. The host port is bound to loopback only. For remote access, keep the service on a private network and expose it through a gateway or reverse proxy with TLS.

To generate a token:

```bash
openssl rand -hex 32
```

To run against an existing MongoDB instance:

```bash
cd src
env CODEGEN_API_TOKEN="your-random-secret" go run .
```

## Environment variables

| Variable | Default | Description |
|---|---|---|
| `CODEGEN_ADDR` | `:3060` | HTTP bind address |
| `CODEGEN_API_TOKEN` | Required | Bearer token; must contain at least 32 bytes |
| `MONGODB_URI` | `mongodb://localhost:27017` | MongoDB connection URI |
| `CODEGEN_CONFIG` | System config directory | Optional path to the TOML configuration file |

## Configuration

On first startup, `codegen.toml` is created in the system configuration directory. Set `CODEGEN_CONFIG` to override its path.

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

Invalid values and unknown keys prevent the API from starting. The API token and HTTP bind address are configured only through environment variables, not TOML.

## Endpoints

All endpoints except `GET /codegen` require:

```http
Authorization: Bearer <CODEGEN_API_TOKEN>
```

| Method | Endpoint | Description |
|---|---|---|
| `GET` | `/codegen` | Health check (`200` or `503`) |
| `POST` | `/codegen/raw` | Generate a code without storing it |
| `POST` | `/codegen` | Generate or replace an owner's code |
| `POST` | `/codegen/validate` | Validate and consume a code |
| `DELETE` | `/codegen/{owner}` | Delete an owner's code |

### Generate a code

```http
POST /codegen
Authorization: Bearer <CODEGEN_API_TOKEN>
Content-Type: application/json
```

```json
{
  "owner": "user-123",
  "digits": 6,
  "expiration_seconds": 300
}
```

Returns `201 Created` with `owner`, `code`, and `expires_at`. Codes are strings, preserving leading zeros. `digits` must be between `min_digits` and `max_digits`.

### Validate a code

```json
{
  "owner": "user-123",
  "code": "084291"
}
```

Returns `200 {"valid": true}` when the code is correct. A successful validation consumes the code. Incorrect or expired codes return `200 {"valid": false}`. After `max_attempts` failed validations for an active code, that code is deleted.

## Responses and limits

- `400`: invalid request or configured limit exceeded.
- `401`: missing or invalid Bearer token.
- `404`: no code exists for the requested owner on `DELETE`.
- `413`: request body exceeds `max_body_bytes`.
- `503`: MongoDB unavailable.

## Tests

```bash
cd src && go test ./...
```

The unit tests use an in-memory store and do not require MongoDB. They do not replace integration tests against a real MongoDB instance.

For the Bruno collection, set the local environment's `apiToken` value to the same secret configured as `CODEGEN_API_TOKEN`.

## Security

Keep the service on a private network, protect service-to-service requests with `CODEGEN_API_TOKEN`, and use HTTPS at the gateway or reverse proxy. Apply rate limits at the gateway as an additional control, especially for code generation and validation.
