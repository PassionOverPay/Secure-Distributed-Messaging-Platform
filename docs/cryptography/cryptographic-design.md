# Cryptographic design intent

This document records intended security properties and responsibilities; it is not a protocol specification. No cryptographic algorithms or protocol implementations are included in this repository.

## Security objectives

- Provide end-to-end confidentiality and integrity for message content between authorized devices.
- Prevent the server from accessing users' private keys or plaintext messages.
- Limit the impact of a later key compromise through forward secrecy and post-compromise recovery properties provided by the selected protocol.
- Make device identity, key changes, and trust verification understandable to users.
- Minimize and protect server-visible metadata, which remains distinct from encrypted message content.

## Client-side cryptographic operations

All private-key operations and message encryption/decryption belong on clients:

- **Identity keys and device identity:** Each device has a cryptographic identity, with public identity information published for peer verification. Account authentication and cryptographic identity verification are separate concerns.
- **Key exchange and prekeys:** A device publishes public signed prekeys and one-time prekeys. Clients use a reviewed Signal-compatible session-establishment protocol, with X3DH or PQXDH-style concepts as appropriate to the selected library and its supported versions. The server acts as a public-key directory and may atomically provide a one-time prekey; it does not perform secret key agreement.
- **Session establishment:** Client devices combine their private identity/prekey material and the peer's public key bundle locally to establish session state. The exact protocol, wire format, and multi-device behavior require a dedicated protocol decision.
- **Double Ratchet:** A reviewed implementation may use Double Ratchet concepts to derive evolving message keys and support forward secrecy and post-compromise security. Ratchet state is sensitive client-side state and must be persisted and updated safely by the client.
- **Group messaging:** Use the Sender Keys approach, with a separate Sender Key for each sending device. Sender Key material and private keys remain client-side; membership alone never grants access to historical decryption keys. Historical access requires an explicit end-to-end encrypted key-sharing operation.
- **Authenticated encryption:** Messages are protected with an established AEAD construction such as ChaCha20-Poly1305 or AES-256-GCM, selected through the reviewed protocol/library rather than ad hoc negotiation. Protocol-required associated data binds relevant envelope context.
- **Key verification and identity changes:** Clients should provide a way to verify peer/device identity keys and clearly notify users when identity changes. The policy for key transparency, recovery, and device revocation remains open.

## Server-side responsibilities and limits

The server may authenticate API clients, authorize conversation membership, store and distribute public key material, accept and persist encrypted envelopes, and route ciphertext to devices. It may store server-visible routing, timing, delivery, and other metadata needed for operation, subject to an explicit minimization and retention policy.

**The server must never have access to users' private keys or plaintext messages.** Transport encryption (TLS/WSS) protects network links but does not replace end-to-end encryption. Backend validation must treat ciphertext as opaque and must not add server-side decryption paths.

## Implementation standard

Production-grade cryptography must rely on established, reviewed implementations and protocols maintained by qualified experts. Do not design custom cryptographic primitives or invent protocol variants. Before implementation, select and review a suitable maintained client library, supported platforms, upgrade policy, interoperability requirements, and security review plan. X25519, Ed25519, HKDF, AEAD, X3DH/PQXDH, and Double Ratchet are planned concepts only, not a commitment to hand-implement those components.
