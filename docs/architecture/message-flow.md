# Planned message lifecycle

This document describes intended behavior, not an implemented protocol. Exact wire formats, retention rules, and acknowledgement semantics remain to be specified.

1. **Compose on the sender's device.** The client creates a message associated with a conversation and target recipient device(s). It assigns a stable client-generated message identifier to support retry deduplication.
2. **Encrypt locally.** The sender's client uses its established per-device cryptographic session to encrypt the message. The backend must never receive the plaintext or private keys. The client produces authenticated ciphertext and the required protocol metadata.
3. **Transmit over HTTPS.** The client submits ciphertext and routing identifiers with `POST /conversations/{conversation_id}/messages`. The authenticated session supplies the sender account and device; caller-provided sender identity is not accepted.
4. **Validate and route.** The API checks that the authenticated device is active, the sender is an active conversation member, and every target device belongs to an active member. Direct messages omit group-key metadata; group messages carry the current group epoch and sender-key ID. Sender-key distribution messages target one recipient device. The API does not decrypt or inspect ciphertext.
5. **Persist in PostgreSQL.** In one transaction, the server locks the conversation to allocate an ordered sequence, stores the ciphertext and message metadata, creates per-device delivery records, and inserts an outbox event. A retry with the same sender-device/client-message ID returns the existing message if its envelope matches; it does not create another message or outbox event.
6. **Schedule asynchronous delivery.** A future outbox publisher will deliver committed events to RabbitMQ. This HTTP request does not publish to RabbitMQ.
7. **Deliver to recipient devices.** A worker or API delivery coordinator locates connected recipient devices and forwards ciphertext through their owning WebSocket instance. Offline recipients retain pending delivery state in PostgreSQL and can retrieve messages after reconnecting.
8. **Decrypt locally.** The recipient's device verifies and decrypts using its local cryptographic session state. It then returns an acknowledgement/receipt that the backend associates with the relevant message and device.

## Reliability and ordering considerations

- **Offline recipients:** Persist pending messages and retry delivery after device reconnection. Define retention, expiration, and multi-device behavior before implementation.
- **Ordering:** Define ordering scope, likely per conversation or per sender-device/conversation, rather than assuming global ordering. Persist server-assigned sequence/order information transactionally if required. Clients must tolerate delayed and out-of-order network delivery.
- **Duplicate delivery:** Retries are expected in a distributed system. Use a stable client message identifier with a suitable uniqueness constraint/idempotency rule, and make delivery handling safe when a recipient receives the same envelope more than once.
- **Acknowledgements:** Distinguish durable server acceptance, broker processing, device delivery, and recipient-device acknowledgement. A broker acknowledgement must not be presented as a recipient delivery receipt.
- **Failure windows:** Database commit and broker publish are not one atomic operation by default. Choose an outbox or equivalent recovery mechanism before claiming reliable asynchronous delivery.
- **Privacy:** Queue payloads and logs should avoid plaintext and should minimize metadata. Acknowledgements and routing state are server-visible metadata and require an explicit privacy and retention policy.
