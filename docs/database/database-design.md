# Initial database design

This is a conceptual model only. It does not define final columns, indexes, constraints, or migrations. Neon PostgreSQL is the planned database; locally hosted PostgreSQL is not part of the current architecture.

## Conceptual entities and relationships

| Entity | Purpose | Expected relationships |
| --- | --- | --- |
| `users` | Account-level identity and lifecycle data. | A user owns one or more devices and may participate in many conversations. |
| `devices` | Registered client installations and device identity/lifecycle metadata. | Each device belongs to one user and may publish identity keys and prekeys; it may send or receive messages. |
| `identity_keys` | Public identity-key material associated with a user/device identity. | Expected to be associated with a device; private identity keys are never stored by the server. Exact key rotation and history model remains open. |
| `signed_prekeys` | Public signed prekeys published by a device for session establishment when the device is offline. | Each record belongs to a device and is authenticated by the associated identity key; lifecycle and replacement policy remain open. |
| `one_time_prekeys` | Consumable public prekeys used to bootstrap sessions. | Each belongs to a device and should be claimed at most once through an atomic operation. |
| `conversations` | Conversation identity and lifecycle metadata. | Has participants through `conversation_participants` and contains messages. |
| `conversation_participants` | Membership relation between users/devices and conversations. | Joins a conversation to its participants; exact user-versus-device granularity and membership history are unresolved. |
| `messages` | Durable encrypted message envelopes and server-visible delivery/order metadata. | Belongs to a conversation and references a sending device; may have delivery receipts. The server stores ciphertext, not plaintext. |
| `delivery_receipts` | Per-recipient/device delivery or read acknowledgement state, according to the eventual receipt model. | References a message and a recipient device or participant; uniqueness/idempotency policy is to be defined. |

Relationships and cardinalities are preliminary. Multi-device fanout, group messaging, deletion semantics, retention, and receipt granularity need domain decisions before schema design.

## Database engineering topics

- **Relational normalization:** Keep account, device, membership, message, and receipt facts in appropriately separate relations; denormalize only with measured justification.
- **Foreign keys and unique constraints:** Enforce ownership and reference integrity in PostgreSQL. Use uniqueness constraints for device identity, membership, prekey consumption, and message idempotency as the final model requires.
- **Transactions and isolation:** Make multi-record operations atomic, including message acceptance/order allocation and prekey reservation. Select isolation levels based on invariants and concurrency testing rather than defaulting to serializable everywhere.
- **Row-level locking:** Evaluate `SELECT ... FOR UPDATE` or equivalent atomic updates for one-time prekey claiming, sequence allocation, and competing delivery-state transitions. Keep lock scope and duration narrow.
- **Indexing and query optimization:** Index actual access patterns such as conversation history, pending delivery, and device key-bundle lookup. Validate with representative query plans and production-like data distributions.
- **Keyset pagination:** Prefer stable cursor/keyset pagination for large conversation histories; avoid unbounded result sets and deep offset scans.
- **Partitioning:** Assess time- or hash-based partitioning for large message tables only after measuring scale and understanding retention, unique constraints, and query routing implications.
- **Neon connection pooling:** Use pgx/pgxpool with explicit pool sizing, timeouts, and lifecycle management. Select Neon pooled versus direct connections for each workload with awareness of transaction/session behavior; do not assume pooled connections preserve session state.
- **SQL-first development:** Keep schema and query behavior explicit in SQL. `golang-migrate` is the planned migration tool; no migrations are created in this scaffolding phase.
