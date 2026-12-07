# Cryptographic design and implementation status

This document describes the experimental direct-message prototype currently in
the frontend. It is a record of implementation details, **not an independent
security review or a production protocol specification**. The implementation
uses standard Web Crypto primitives but composes them into a custom protocol;
the repository's production standard remains a maintained, independently
reviewed protocol and library.

## Current direct-message prototype

### Device keys and enrollment

- Each browser device has an Ed25519 signing identity and a P-256 ECDH key
  pair. Private keys are non-extractable `CryptoKey` values persisted in the
  `relay-auth` IndexedDB database. The encryption-key public value is standard
  Base64 of the uncompressed 65-byte P-256 point.
- `POST /auth/devices/enroll` accepts `identity_key_public`,
  `encryption_key_public`, and `registration_id`. Migration
  `000006_device_encryption_keys` adds a nullable `devices.encryption_key_public`
  column. A legacy registration with the same Ed25519 identity can populate
  this column once without rotating that identity.
- Existing browser records without an encryption key and without an
  `identityVersion` are treated as legacy and upgraded during an explicit OTP
  enrollment. A versioned record with missing or invalid keys is not silently
  replaced. Losing browser key data can make previously received messages
  undecryptable; there is no key backup or recovery process.

### Key directory and TOFU

`GET /conversations/{conversation_id}/keys` requires authentication and active
conversation membership. It is available for direct conversations only and
returns `conversation_id`, `requester_device_id`, and exactly one `recipient`
device containing its user/device IDs, Ed25519 and P-256 public keys, and
`sha256:<lowercase hex>` fingerprints. The endpoint refuses missing keys and
multiple active recipient devices; group and multi-device encryption are not
implemented.

On first use, the browser pins the peer device ID and both fingerprints in
IndexedDB, scoped to the conversation and peer user. Fingerprint changes stop
send and receive operations until the user explicitly confirms the displayed
new values. The UI recommends comparing fingerprints over a separate trusted
channel. Trust on first use (TOFU) cannot identify a malicious directory on
the first connection, and this prototype has no key transparency service.

### Message envelope and algorithms

The client uses ECDH over P-256, HKDF-SHA-256, AES-256-GCM with a 128-bit tag,
and Ed25519 signatures. Each message uses a fresh random 32-byte HKDF salt and
12-byte GCM nonce. Protocol version 1 identifies the algorithm suite as
`ECDH-P256/HKDF-SHA256/AES-256-GCM/Ed25519`.

The UTF-8 envelope is canonical JSON with these fields, in this order:

1. `protocol_version`, `algorithm`
2. `conversation_id`, `sender_user_id`, `sender_device_id`,
   `recipient_user_id`, `recipient_device_id`, `client_message_id`
3. `sender_identity_fingerprint`, `sender_encryption_fingerprint`,
   `recipient_encryption_fingerprint`, `sender_encryption_key_public`
4. `salt`, `nonce`, `ciphertext`, `signature`

Binary fields are standard Base64. The parser rejects missing/extra fields,
non-canonical JSON, invalid identifiers, invalid key fingerprints, and
incorrect salt, nonce, ciphertext, or signature lengths. A fixed-order JSON
array binds the conversation, identities, devices, client ID, and key
fingerprints into the HKDF context and AES-GCM associated data, with distinct
`notwhatsapp-e2ee-v1/hkdf` and `notwhatsapp-e2ee-v1/aad` domain prefixes. A
separate `notwhatsapp-e2ee-v1/signature` domain prefix signs a fixed-order array containing
the envelope version, suite, bindings, sender public key, salt, nonce, and
ciphertext. The receiver verifies the Ed25519 signature against the directory
key and checks that all sender/recipient IDs and fingerprints match the
directory, local device, conversation, and local TOFU pin before decryption.

These domain prefixes are part of the cryptographic protocol, not display
branding. Replacing the previous `relay-e2ee-v1` prefixes changes signature
verification and key derivation; existing envelopes created with those
prefixes are incompatible with this implementation even though the envelope
protocol version remains 1.

The backend receives only the encoded ciphertext envelope and routing
metadata. It does not validate the envelope signature or decrypt content.
This design's static ECDH device keys do not provide forward secrecy,
post-compromise recovery, or ratcheting.

## Local persistence, transport, and limits

The browser stores both decrypted received plaintext and outgoing retry
plaintext in the `relay-messages` IndexedDB database. It also stores ciphertext,
per-conversation sync cursors, and pending ACK IDs. Verified incoming messages
and cursor/ACK state are persisted in a transaction before ACK; retry state is
persisted before the submission request. This survives reloads but is not
encrypted at rest and is accessible to same-origin JavaScript and browser
profile access. Clearing site data removes these keys and local message state.

The server can observe account/device IDs, conversation and routing metadata,
sequence numbers, key fingerprints, timestamps, delivery state, and ciphertext
length. TLS/WSS protects network links but is separate from application-layer
message encryption.

## Production requirements

This custom implementation explicitly does not meet the production
cryptography standard. It has not received an independent cryptographic
protocol review and lacks forward secrecy, ratcheting, post-compromise
recovery, key transparency, recovery, group encryption, and multiple recipient
device support. Do not rely on it for sensitive or production communications.
Before production use, replace it with a maintained, independently reviewed
protocol/library and review its key lifecycle, browser storage, migration,
interoperability, and operational threat model. Do not weaken the backend's
ciphertext validation or describe this prototype as audited or fully secure.
