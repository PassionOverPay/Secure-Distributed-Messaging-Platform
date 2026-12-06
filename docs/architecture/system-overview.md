# System overview

## Architecture

The planned system is a domain-oriented modular monolith. A single Go backend codebase owns the business domains and their interfaces, while separate API and worker executables provide different runtime entry points. External systems are accessed through adapters in `backend/infrastructure/`; domain packages should not depend directly on vendor-specific clients.

The React/TypeScript client will connect to the API over HTTPS for standard operations and secure WebSockets (WSS) for real-time events and message delivery. Message bodies are intended to remain end-to-end encrypted: the server handles ciphertext and the minimum routing metadata needed to deliver it, not plaintext.

## Backend domain responsibilities

- **auth** — planned identity verification, authentication, authorization, and token/session policy. Exact authentication flows remain to be designed.
- **users** — user lifecycle and user-level profile data.
- **devices** — registered devices and their association with users; device identity lifecycle.
- **cryptography** — server-side coordination of public identity keys, signed prekeys, one-time prekeys, and key-bundle access. Private-key operations and message cryptography belong on clients.
- **conversations** — conversation lifecycle, participant membership, and membership authorization.
- **messaging** — message acceptance, ciphertext persistence coordination, delivery state, and acknowledgements.
- **realtime** — WebSocket transport, connection lifecycle, and delivery of events to connected clients.
- **infrastructure/config** — loading and validating runtime configuration.
- **infrastructure/postgres** — PostgreSQL connectivity and persistence adapters using pgx; SQL remains the source of query and schema behavior.
- **infrastructure/rabbitmq** — asynchronous task publishing and consumption adapters.
- **infrastructure/redis** — ephemeral presence/cache and cross-instance event adapters.

These are intended ownership boundaries, not implementations. Domain interfaces and dependency directions will be refined as use cases are introduced.

## API and worker processes

The **API process** (`cmd/api`) is planned to accept REST requests, establish WebSocket connections, enforce request-level authentication and authorization, and coordinate synchronous domain operations. It should remain stateless between requests where practical; durable state belongs in PostgreSQL.

The **worker process** (`cmd/worker`) is planned to consume asynchronous work and perform background delivery/retry tasks. It will share domain behavior and infrastructure adapters with the API, but it will have its own startup, shutdown, health, and concurrency lifecycle.

Separating entry points allows API and background capacity to scale independently without decomposing the application into premature microservices.

## Distributed infrastructure

- **Neon PostgreSQL** is the durable source of truth for users, devices, conversations, ciphertext messages, and delivery state. The application will use pgx/pgxpool and SQL-first access. Production and local connection configuration must account for Neon pooled and direct endpoints as appropriate.
- **RabbitMQ** is intended for durable asynchronous task distribution, such as dispatching persisted messages for delivery and retrying transient failures. It does not replace PostgreSQL as the system of record. Queue messages should contain ciphertext and routing identifiers only, not plaintext.
- **Redis** is intended for short-lived presence, cache entries, and low-latency event propagation between backend instances. It is not the authoritative store for durable messages or delivery state.

The exact queue topology, retry/dead-letter policy, Redis data model, and transactional handoff from PostgreSQL to RabbitMQ are unresolved design decisions.

## Multiple backend instances

The design should allow multiple API instances to serve clients and multiple worker instances to process independent work. PostgreSQL provides shared durable state; RabbitMQ distributes work across workers; Redis can propagate presence or routing hints between API instances. Each API instance owns its live WebSocket connections, so cross-instance delivery needs an explicit routing strategy and reconnect behavior. Correctness must not depend solely on in-memory process state or Redis availability.

Load balancing, connection draining, delivery ownership, and failure recovery policies will be specified before horizontal deployment is implemented.
