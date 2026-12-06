# Planned message lifecycle

This document describes intended behavior, not an implemented protocol. Exact wire formats, retention rules, and acknowledgement semantics remain to be specified.

1. **Compose on the sender's device.** The client creates a message associated with a conversation and target recipient device(s). It assigns a stable client-generated message identifier to support retry deduplication.
2. **Encrypt locally.** The sender's client uses its established per-device cryptographic session to encrypt the message. The backend must never receive the plaintext or private keys. The client produces authenticated ciphertext and the required protocol metadata.
3. **Transmit over WebSockets.** The client submits the ciphertext and routing identifiers over WSS. REST may be used for setup operations such as retrieving public key bundles; the exact API contract is not yet defined.
4. **Validate and route.** The API authenticates the sending account/device, checks conversation membership and allowed target devices, validates message envelope limits and identifiers, then coordinates persistence. It must not decrypt or inspect message content.
5. **Persist in PostgreSQL.** The backend stores ciphertext, routing and protocol metadata, sender/device references, and the durable delivery state. Persistence should be committed before the system reports durable acceptance. Database schema and transaction boundaries are not yet finalized.
6. **Schedule asynchronous delivery.** After persistence, delivery work is made available to RabbitMQ workers. A transactional outbox or another reliable database-to-broker handoff should be evaluated to prevent a committed message from being stranded if publishing fails.
7. **Deliver to recipient devices.** A worker or API delivery coordinator locates connected recipient devices and forwards ciphertext through their owning WebSocket instance. Offline recipients retain pending delivery state in PostgreSQL and can retrieve messages after reconnecting.
8. **Decrypt locally.** The recipient's device verifies and decrypts using its local cryptographic session state. It then returns an acknowledgement/receipt that the backend associates with the relevant message and device.

## Reliability and ordering considerations

- **Offline recipients:** Persist pending messages and retry delivery after device reconnection. Define retention, expiration, and multi-device behavior before implementation.
- **Ordering:** Define ordering scope, likely per conversation or per sender-device/conversation, rather than assuming global ordering. Persist server-assigned sequence/order information transactionally if required. Clients must tolerate delayed and out-of-order network delivery.
- **Duplicate delivery:** Retries are expected in a distributed system. Use a stable client message identifier with a suitable uniqueness constraint/idempotency rule, and make delivery handling safe when a recipient receives the same envelope more than once.
- **Acknowledgements:** Distinguish durable server acceptance, broker processing, device delivery, and recipient-device acknowledgement. A broker acknowledgement must not be presented as a recipient delivery receipt.
- **Failure windows:** Database commit and broker publish are not one atomic operation by default. Choose an outbox or equivalent recovery mechanism before claiming reliable asynchronous delivery.
- **Privacy:** Queue payloads and logs should avoid plaintext and should minimize metadata. Acknowledgements and routing state are server-visible metadata and require an explicit privacy and retention policy.
