# Secure Distributed Messaging Platform

## Overview

Secure Distributed Messaging Platform is a planned real-time messaging application inspired by Signal and WhatsApp. It is intended to explore end-to-end encryption, reliable distributed message processing, concurrent Go services, and careful relational database engineering.

**Current status: Neon connectivity foundation.** The repository now includes a minimal Go API process with liveness and PostgreSQL readiness endpoints. Messaging, authentication, database schema/migrations, cryptographic functions, frontend components, and worker processing are not implemented.

## Objectives

- Keep message content end-to-end encrypted so the server cannot read plaintext.
- Support multiple devices and reliable message delivery, including offline recipients.
- Use a modular Go backend that can scale across API and worker instances.
- Use PostgreSQL as the durable source of truth and asynchronous infrastructure for delivery work.
- Make security, concurrency, observability, and testability architectural concerns from the beginning.

## Planned architecture

The backend is organized as a domain-oriented modular monolith. The API process will expose REST operations and WebSocket connections; a separate worker process will handle asynchronous jobs. Both will use shared domain boundaries and infrastructure adapters. The React/TypeScript frontend will communicate with the API over HTTPS and real-time connections over secure WebSockets.

Neon PostgreSQL is configured for durable relational data, with `pgx`/`pgxpool` using the pooled `DATABASE_URL` for application traffic. RabbitMQ is planned for durable asynchronous work distribution. Redis is planned for ephemeral presence, caching, and cross-instance event propagation; neither has been provisioned or integrated.

## Planned technology stack

| Area | Planned technology | Intended role |
| --- | --- | --- |
| Backend | Go | Domain services, REST/WebSocket API, asynchronous workers |
| Frontend | React, TypeScript | Component-based client application |
| API | REST, WebSockets | Standard operations and real-time delivery |
| Database | Neon PostgreSQL | Durable relational persistence |
| Database access | `pgx` / `pgxpool`, SQL | PostgreSQL driver and connection pooling; no ORM planned |
| Migrations | `golang-migrate` | Versioned schema changes when implementation begins |
| Asynchronous processing | RabbitMQ | Durable task distribution and message-delivery work |
| Ephemeral distributed state | Redis | Presence, caching, and cross-instance event propagation |
| Cryptography | Reviewed Signal-compatible implementation | Client-side key agreement, session establishment, and message encryption |
| Local infrastructure | Docker (later) | Repeatable development and deployment services |

## Repository structure

```text
backend/
  cmd/
    api/                 # Planned HTTP and WebSocket entry point
    worker/              # Planned asynchronous worker entry point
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
    rabbitmq/              # RabbitMQ adapters
    redis/                 # Redis adapters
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

The API reads `DATABASE_URL` from the process environment. For local development it loads the ignored `.env.local` (or `.env`) file without overriding variables already set in the environment. The Neon CLI creates `.env.local`; do not commit it.

Requirements: Go 1.25 or newer and Node.js/npm.

```sh
npm run build
npm start
```

The current API binds to `127.0.0.1` on `API_PORT` (default `8080`). `GET /health/live` checks process liveness; `GET /health/ready` pings Neon PostgreSQL. These are infrastructure checks only, not product endpoints. No schema or migrations are applied. Neon PostgreSQL is configured; Docker Compose and local PostgreSQL are intentionally not part of this setup.

See [the development roadmap](docs/development/development-roadmap.md) for the planned implementation sequence and the architecture documents for detailed design intent.
