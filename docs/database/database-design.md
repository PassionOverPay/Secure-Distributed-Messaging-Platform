# Initial database design

This document describes the broader conceptual model; the initial concrete schema is defined by `backend/migrations/000001_initial_schema.up.sql`. Neon PostgreSQL is the planned database; locally hosted PostgreSQL is not part of the current architecture.

## Conceptual entities and relationships

| Entity | Purpose | Expected relationships |
| --- | --- | --- |
| `users` | Account-level identity and lifecycle data. | A user owns one or more devices and may participate in many conversations. |
| `devices` | Registered client installations and device identity/lifecycle metadata. | Each device belongs to one user and stores an Ed25519 identity public key. Migration `000006_device_encryption_keys` adds an optional 65-byte P-256 ECDH public key for the experimental direct-message prototype; private keys remain client-side. |
| `identity_keys` | Public identity-key material associated with a user/device identity. | Expected to be associated with a device; private identity keys are never stored by the server. Exact key rotation and history model remains open. |
| `signed_prekeys` | Public signed prekeys published by a device for session establishment when the device is offline. | Each record belongs to a device and is authenticated by the associated identity key; lifecycle and replacement policy remain open. |
| `one_time_prekeys` | Consumable public prekeys used to bootstrap sessions. | Each belongs to a device and should be claimed at most once through an atomic operation. |
| `conversations` | Conversation identity and lifecycle metadata. | Has participants through `conversation_members` and contains messages. |
| `conversation_members` | User membership history for conversations. | Active membership is unique per user and conversation; leaving sets `left_at`, and rejoining creates a new row. |
| `messages` | Durable encrypted message envelopes and server-visible delivery/order metadata. | Belongs to a conversation and references a sending device; may have delivery receipts. The server stores ciphertext, not plaintext. |
| `delivery_receipts` | Per-user delivery or read acknowledgement state. | References a message and recipient user; technical delivery tracking is maintained separately per device. |

The initial schema uses user-level conversation membership and preserves membership history. Group membership management is restricted to owners and admins at the application layer; the database records roles and enforces a single active owner. Multi-device fanout, deletion semantics, retention, and receipt idempotency still need domain decisions.

## Database engineering topics

- **Relational normalization:** Keep account, device, membership, message, and receipt facts in appropriately separate relations; denormalize only with measured justification.
- **Foreign keys and unique constraints:** Enforce ownership and reference integrity in PostgreSQL. Use uniqueness constraints for device identity, membership, prekey consumption, and message idempotency as the final model requires.
- **Transactions and isolation:** Make multi-record operations atomic, including message acceptance/order allocation and prekey reservation. Select isolation levels based on invariants and concurrency testing rather than defaulting to serializable everywhere.
- **Row-level locking:** Evaluate `SELECT ... FOR UPDATE` or equivalent atomic updates for one-time prekey claiming, sequence allocation, and competing delivery-state transitions. Keep lock scope and duration narrow.
- **Indexing and query optimization:** Index actual access patterns such as conversation history, pending delivery, and device key-bundle lookup. Validate with representative query plans and production-like data distributions.
- **Keyset pagination:** Prefer stable cursor/keyset pagination for large conversation histories; avoid unbounded result sets and deep offset scans.
- **Partitioning:** Assess time- or hash-based partitioning for large message tables only after measuring scale and understanding retention, unique constraints, and query routing implications.
- **Neon connection pooling:** Use pgx/pgxpool with explicit pool sizing, timeouts, and lifecycle management. Select Neon pooled versus direct connections for each workload with awareness of transaction/session behavior; do not assume pooled connections preserve session state.
- **SQL-first development:** Keep schema and query behavior explicit in SQL. Use `golang-migrate` for schema migrations; run them explicitly from `backend` with `go run ./cmd/migrate up` or `go run ./cmd/migrate down` (`down` reverts one migration). Migrations use `DATABASE_URL_UNPOOLED`; normal application queries continue to use the pooled `DATABASE_URL`.
