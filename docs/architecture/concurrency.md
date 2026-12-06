# Concurrency model

Go concurrency is planned for independent network connections, asynchronous I/O, and bounded background work. Concurrency is the structuring of multiple tasks that can make progress independently; parallel execution is simultaneous execution on multiple CPU cores. Goroutines enable concurrency but do not guarantee parallelism. Runtime scheduling and available CPU resources determine how much work runs in parallel.

## API and WebSocket connections

The API will handle concurrent requests through Go's HTTP server and will manage each WebSocket connection with clearly owned read and write loops. Connection state must be bounded and cleaned up on disconnect. Writes to a WebSocket connection must follow the chosen library's concurrency rules; a single writer or explicit serialization is a likely ownership model. Per-connection queues need limits and backpressure so slow clients cannot cause unbounded memory growth.

Each API instance owns its own active sockets. Redis may provide presence or cross-instance event hints, but the delivery design must account for stale presence and failed instances. Durable message availability remains recoverable from PostgreSQL.

## Worker pools and message processing

Background processing should use bounded worker pools rather than spawning an unlimited goroutine per message. Work queues, concurrency limits, retry policy, cancellation, graceful shutdown, and overload behavior must be explicit. RabbitMQ provides cross-process work distribution; in-process Go channels may coordinate bounded local work but are not a durable queue.

Independent conversations can be processed concurrently, subject to per-conversation ordering and idempotency rules. Work for the same ordering key may need serialization or partitioned ownership, while unrelated conversations should not block each other unnecessarily.

## Shared state and cryptographic state

Shared mutable server state requires explicit synchronization or transactional storage semantics. Use database constraints and transactions for cross-process invariants rather than relying on process-local mutexes.

Cryptographic session secrets and ratchet state are intended to be client-owned. Clients must serialize updates to the same session state or use their cryptographic library's documented safe concurrency model; concurrent sends/receives on one ratchet session must not race or reuse state. The backend must not keep private ratchet state.

## Horizontal scaling and correctness

Multiple API and worker processes introduce distributed concurrency: in-memory locks do not coordinate across instances. Use PostgreSQL transactions/locking, broker ownership/acknowledgement semantics, idempotency, and Redis only for suitable ephemeral coordination. Define timeouts, retry limits, backpressure, and graceful shutdown behavior at each boundary. Never rely on exactly-once message processing; design for at-least-once delivery with idempotent effects where appropriate.
