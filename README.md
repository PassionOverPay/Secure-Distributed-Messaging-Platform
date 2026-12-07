# Secure Distributed Messaging Platform

## Overview

Secure Distributed Messaging Platform is a planned real-time messaging application inspired by Signal and WhatsApp. It is intended to explore end-to-end encryption, reliable distributed message processing, concurrent Go services, and careful relational database engineering.

**Current status: integrated messaging prototype.** The Go API and React/TypeScript frontend support OTP authentication, device enrollment, conversations, encrypted message transport, offline synchronization, and WebSocket delivery. The browser has an experimental direct-message encryption prototype; it is not an independently reviewed protocol and is not production-ready. Group encryption, multiple recipient devices, forward secrecy, and a reviewed ratcheting protocol are not implemented.

## Objectives

- Keep message content end-to-end encrypted so the server cannot read plaintext.
- Support multiple devices and reliable message delivery, including offline recipients.
- Use a modular Go backend that can scale across API and worker instances.
- Use PostgreSQL as the durable source of truth and asynchronous infrastructure for delivery work.
- Make security, concurrency, observability, and testability architectural concerns from the beginning.

## Planned architecture

The backend is organized as a domain-oriented modular monolith. The API process will expose REST operations and WebSocket connections; a separate worker process will handle asynchronous jobs. Both will use shared domain boundaries and infrastructure adapters. The React/TypeScript frontend will communicate with the API over HTTPS and real-time connections over secure WebSockets.

PostgreSQL provides durable user, device, and session storage through `pgx` and SQL migrations. RabbitMQ provides the durable development event queue; Redis stores temporary OTP and device-enrollment state.

## Planned technology stack

| Area | Planned technology | Intended role |
| --- | --- | --- |
| Backend | Go | Domain services, REST/WebSocket API, asynchronous workers |
| Frontend | React, TypeScript | Component-based client application |
| API | REST, WebSockets | Standard operations and real-time delivery |
| Database | Neon PostgreSQL | Durable relational persistence |
| Database access | `pgx` / `pgxpool`, SQL | PostgreSQL driver and connection pooling; no ORM planned |
| Migrations | `golang-migrate` | Versioned schema changes when implementation begins |
| Asynchronous processing | RabbitMQ | Durable development event queue |
| Temporary data | Redis | Worker key lookup in the integration prototype |
| Cryptography | Experimental browser prototype; reviewed protocol is still required | Direct-message transport prototype only; not production-ready |
| Local infrastructure | Docker (later) | Repeatable development and deployment services |

## Repository structure

```text
backend/
  cmd/
    api/                 # HTTP API and development event publisher
    worker/              # Asynchronous development event consumer
  auth/                  # Authentication and authorization domain
  users/                 # User lifecycle and profile domain
  devices/               # Device registration and device identity domain
  cryptography/          # Server-side public-key coordination only
  messaging/             # Message acceptance, persistence, and delivery coordination
  conversations/         # Conversation membership and lifecycle
  realtime/               # WebSocket transport and connection management
  infrastructure/
    config/               # Configuration loading and validation
    postgres/              # PostgreSQL / pgx adapters
    rabbitmq/              # Durable event publisher and consumer
    redis/                 # Redis client adapter
    config/                # Environment configuration
  migrations/              # Versioned SQL migration files
  go.mod
frontend/
  src/                     # React/TypeScript application source
docs/
  architecture/
  database/
  cryptography/
  development/
deployments/
tests/
  integration/
  performance/
  security/
```

## Planned features

- User authentication and multi-device management.
- Public identity-key and prekey publication and retrieval.
- Client-side secure session establishment and end-to-end encrypted messaging.
- Real-time delivery, acknowledgements, receipts, and offline message retrieval.
- Distributed processing across multiple API and worker instances.
- Security, integration, and performance validation.

## Security principles

- Private keys and plaintext message content remain on clients; the server must not have access to either.
- Use established, independently reviewed cryptographic protocols and libraries; do not create custom cryptographic primitives.
- Treat transport security and end-to-end encryption as separate protections.
- Minimize sensitive metadata, validate all server-facing inputs, and protect key changes with clear verification and notification flows.
- Keep secrets out of source control; `.env.example` contains placeholders only.

## Development

The API and worker load the ignored `.env.local` (or `.env`) file without overriding variables already set in the environment. The Neon CLI creates `.env.local`; do not commit it. The local RabbitMQ and Redis Compose setup is documented in [the integration prototype guide](docs/development/infrastructure-prototype.md).

Requirements: Go 1.26 or newer and Node.js 20.19+ or 22.12+ with npm.

From the repository root, install and start the frontend:

```powershell
Set-Location frontend
npm install
npm run dev
```

The Vite development server prints its local URL. Create a production build with `npm run build`, or preview it locally with `npm run preview`.

The API binds to `127.0.0.1` on `API_PORT` (default `8080`). `GET /health/live` checks process liveness and `GET /health/ready` checks RabbitMQ, PostgreSQL, and Redis. `POST /dev/events` publishes a small JSON event to the durable `dev.events` queue. Start the separate worker with `go run ./cmd/worker` from `backend`.

The API requires SMTP configuration to send email verification codes. Set `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, and `SMTP_FROM`; the SMTP server must support STARTTLS.

Authentication endpoints are `POST /auth/otp/request`, `POST /auth/otp/verify`, `POST /auth/devices/enroll`, `POST /auth/refresh`, `POST /auth/logout`, and `POST /auth/logout-all`. Successful OTP verification returns a five-minute, single-use enrollment token. Device enrollment accepts `device_name`, `identity_key_public` (standard Base64-encoded raw 32-byte Ed25519 public key), `encryption_key_public` (standard Base64-encoded uncompressed 65-byte P-256 public key), and positive `registration_id`; active registration IDs are unique per user, and an identical registration retry with a fresh enrollment token returns the existing device. The endpoint does not accept a client-selected user ID or private key. The server validates key encoding and length but does not perform protocol-level Ed25519 point validation. Apply migration `000006_device_encryption_keys` to enable the additive encryption-key field; older browser identities are upgraded after email verification without replacing their Ed25519 identity.

Successful device enrollment creates a session and returns opaque access and refresh tokens. Access tokens last 15 minutes; refresh tokens last at most 30 days and rotate on use. Only SHA-256 token hashes are persisted. Reuse of a consumed refresh token revokes its session. Logout revokes the authenticated session, and logout-all revokes the authenticated user's sessions. Apply migration `000004_sessions` before using session endpoints. The API listener itself uses HTTP on loopback; production deployments must expose token-bearing endpoints only through a trusted TLS-terminating proxy or equivalent HTTPS configuration.

The WebSocket transport uses `POST /auth/ws-ticket` with a valid bearer access token, then connects to `GET /ws?ticket=...`. Tickets are single-use, expire after 30 seconds, and are stored in Redis by ticket hash. Configure `WS_ALLOWED_ORIGINS` as a comma-separated list of exact browser origins (for example `http://localhost:5173`); wildcard origins are rejected. The server emits `server.ready` control events and `message.created` events containing persisted message metadata and ciphertext. Ensure any TLS-terminating proxy or access logger redacts the `ticket` query parameter. Logout and logout-all close matching connections in the current API process; an already-established connection on another API instance requires a future cross-instance revocation/disconnection mechanism for immediate logout.

The frontend sends direct messages to `POST /conversations/{conversation_id}/messages`, resolves the single supported recipient device through `GET /conversations/{conversation_id}/keys`, and synchronizes pending deliveries through `GET /conversations/{conversation_id}/messages/sync` followed by `POST /conversations/{conversation_id}/messages/ack`. Sync acknowledgements follow successful local IndexedDB persistence. Direct-message key lookup is limited to direct conversations with exactly one active recipient device. See [the frontend integration notes](frontend/README.md) and [the cryptographic design and limitations](docs/cryptography/cryptographic-design.md).

### PostgreSQL integration tests

The PostgreSQL integration tests use `TEST_DATABASE_URL`. Point it to a dedicated test database and use a role that can create schemas in that database. Each integration-test pool creates a unique schema, verifies that its connection uses that schema before applying migrations, and drops only that generated schema during normal cleanup. Do not point this setting at a development or production database.

In PowerShell, from the repository root:

```powershell
$env:TEST_DATABASE_URL = 'postgres://<test-user>:<password>@localhost:5432/<dedicated-test-db>?sslmode=disable'
Set-Location backend
go test ./infrastructure/postgres -v -count=1
```

The same command exercises the parallel schema-isolation regression test. Without `TEST_DATABASE_URL`, database-backed tests are skipped.

See [the development roadmap](docs/development/development-roadmap.md) for the planned implementation sequence and the architecture documents for detailed design intent.
