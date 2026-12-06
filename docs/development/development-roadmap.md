# Development roadmap

This roadmap is incremental and describes expected deliverables, not a schedule. Each phase should include appropriate design review and focused validation before the next capability builds on it.

| Phase | Expected deliverable |
| --- | --- |
| 1. Project scaffolding and infrastructure | Reproducible Go and frontend project setup, configuration conventions, logging/health foundations, and local Docker-based RabbitMQ/Redis/application services. Continue using Neon PostgreSQL rather than adding a local PostgreSQL container. |
| 2. Database design and migrations | Reviewed relational schema, SQL query conventions, initial `golang-migrate` migrations, and pgx/pgxpool connection lifecycle with Neon. |
| 3. User authentication and device management | Authenticated account lifecycle, device registration/revocation, and authorization boundaries with security-focused tests. |
| 4. Cryptographic identity and key exchange | Selected reviewed client cryptography implementation; client identity-key lifecycle and safe server-side public-key/prekey publication and retrieval. |
| 5. Secure session establishment | Client-side session establishment and device-to-device protocol integration, including identity verification and key-change handling. |
| 6. Real-time messaging | API REST and WebSocket contracts, authenticated connection handling, and encrypted envelope submission/routing between connected devices. |
| 7. Message persistence and offline delivery | Durable ciphertext storage, ordering/idempotency rules, offline retrieval, retry semantics, and acknowledgement distinctions. |
| 8. RabbitMQ integration | Durable work queues, worker process lifecycle, retry/dead-letter policy, and reliable database-to-broker handoff (for example, an outbox pattern). |
| 9. Redis integration | Bounded presence/cache behavior and cross-instance event propagation with explicit expiration and Redis-failure behavior. |
| 10. Multiple backend instances | Load-balanced API instances and horizontally scaled workers with cross-instance delivery, graceful reconnect/failover behavior, and distributed correctness tests. |
| 11. Performance and concurrency benchmarks | Representative throughput/latency benchmarks, pool and worker sizing, backpressure validation, and measured bottleneck remediation. |
| 12. Security and integration testing | Automated integration and security test suites, threat-model review, cryptographic library review, dependency checks, and operational security sign-off. |

The sequencing may change after protocol selection, data-model review, and infrastructure constraints are understood. Security design and privacy review should inform every phase rather than being deferred to the final phase.
