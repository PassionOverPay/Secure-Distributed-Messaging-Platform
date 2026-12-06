# Secure Distributed Messaging Platform

## Overview

Secure Distributed Messaging Platform is a planned real-time messaging application inspired by Signal and WhatsApp. It is intended to explore end-to-end encryption, reliable distributed message processing, concurrent Go services, and careful relational database engineering.

**Current status: infrastructure integration prototype.** The Go API can publish development events to RabbitMQ, and a separate worker retrieves a configured value from Redis before acknowledging each valid event. User authentication, product messaging, database schema/migrations, cryptographic functions, and frontend components are not implemented.

## Objectives

- Keep message content end-to-end encrypted so the server cannot read plaintext.
- Support multiple devices and reliable message delivery, including offline recipients.
- Use a modular Go backend that can scale across API and worker instances.
- Use PostgreSQL as the durable source of truth and asynchronous infrastructure for delivery work.
- Make security, concurrency, observability, and testability architectural concerns from the beginning.

## Planned architecture

The backend is organized as a domain-oriented modular monolith. The API process will expose REST operations and WebSocket connections; a separate worker process will handle asynchronous jobs. Both will use shared domain boundaries and infrastructure adapters. The React/TypeScript frontend will communicate with the API over HTTPS and real-time connections over secure WebSockets.

Neon PostgreSQL is configured for future durable relational data. This prototype does not connect to PostgreSQL. RabbitMQ provides the durable development event queue; Redis is used by the worker for a temporary key lookup.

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
| Cryptography | Reviewed Signal-compatible implementation | Client-side key agreement, session establishment, and message encryption |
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
  cryptography/          # Server-side public-key and key-bundle coordination only
  messaging/             # Message acceptance, persistence, and delivery coordination
  conversations/         # Conversation membership and lifecycle
  realtime/               # WebSocket transport and connection management
  infrastructure/
    config/               # Configuration loading and validation
    postgres/              # PostgreSQL / pgx adapters
    rabbitmq/              # Durable event publisher and consumer
    redis/                 # Redis client adapter
    config/                # Environment configuration
  migrations/              # Future SQL migration files
  go.mod
frontend/
  src/                     # Future React/TypeScript application source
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

Requirements: Go 1.25 or newer and Node.js/npm.

```sh
npm run build
npm start
```

The API binds to `127.0.0.1` on `API_PORT` (default `8080`). `GET /health/live` checks process liveness and `GET /health/ready` checks the RabbitMQ connection. `POST /dev/events` publishes a small JSON event to the durable `dev.events` queue. Start the separate worker with `go run ./cmd/worker` from `backend`. No PostgreSQL connection or schema/migrations are used by this prototype.

The API requires SMTP configuration to send email verification codes. Set `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, and `SMTP_FROM`; the SMTP server must support STARTTLS.

See [the development roadmap](docs/development/development-roadmap.md) for the planned implementation sequence and the architecture documents for detailed design intent.
