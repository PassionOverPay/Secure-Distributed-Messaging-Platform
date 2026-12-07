# notWhatsapp frontend

## Local development

Start the API from `backend` with `go run ./cmd/api` after configuring its
database, Redis, RabbitMQ, OTP email sender, and authentication secrets. Its
default address is `http://127.0.0.1:8080`.

In another terminal:

```powershell
Set-Location frontend
npm ci
Copy-Item .env.example .env.local
npm run dev
```

The development server is available at `http://127.0.0.1:5173`. Set
`VITE_API_BASE_URL` in `frontend/.env.local` to override the API address.
Configure `API_ALLOWED_ORIGINS` on the backend to a comma-separated list of
explicit frontend origins in production. The development default is
`http://127.0.0.1:5173` and `http://localhost:5173`; wildcard origins are
rejected.

## Authentication

The authentication sequence follows the backend contracts:

1. `POST /auth/otp/request` accepts `{ "email": "..." }` and returns `202` with
   `{ "status": "accepted" }`.
2. `POST /auth/otp/verify` accepts `{ "email": "...", "code": "123456" }` and
   returns the verified user and a short-lived `enrollment_token`; it does not
   return session credentials.
3. `POST /auth/devices/enroll` uses that enrollment token with the generated
   Ed25519 public key and registration ID to create a device and session.
   `POST /auth/refresh` rotates the refresh token, and `POST /auth/logout`
   revokes the active session.

The browser generates non-extractable Ed25519 identity and P-256 ECDH keys;
their private keys are saved in IndexedDB. Legacy browser identities are
upgraded after OTP sign-in without replacing the existing Ed25519 identity.
Versioned but missing or invalid keys are not silently replaced. Access tokens stay in memory. The
rotating refresh token and verified user identity are saved in IndexedDB so a
reload can restore the session. Because the current API returns refresh tokens
in JSON, same-origin JavaScript can access the stored token; this design does
not protect it from a successful same-origin script injection.

## Conversations

The authenticated conversation interface uses the backend `GET /conversations`,
`POST /conversations`, and `GET /conversations/{conversation_id}` endpoints.
Conversation creation accepts a type (`direct` or `group`) and participant UUIDs
excluding the current user. The API does not provide contact display names or a
group name, so direct and group entries use neutral labels, and group names
cannot be set yet. The page shows participant roles but does not expose their
database UUIDs.

## Messages and realtime delivery

For direct conversations, the client resolves the other participant's device
with `GET /conversations/{conversation_id}/keys`. The endpoint is
membership-authorized and returns the recipient's Ed25519 and P-256 public
keys, SHA-256 fingerprints, and requester device ID. It supports only one
active recipient device and rejects groups, missing keys, and multiple active
recipient devices.

The current browser prototype uses P-256 ECDH, HKDF-SHA-256, AES-256-GCM, and
Ed25519 signatures in protocol version 1. First use stores a TOFU pin for the
peer's identity and encryption fingerprints; changed keys block sending and
receiving until the user confirms the new fingerprints. TOFU cannot detect a
malicious directory on first use, so fingerprints should be compared through
a separate trusted channel. This is a custom prototype, not an independently
reviewed protocol. It does not provide forward secrecy, ratcheting,
post-compromise recovery, group encryption, or multi-device support. Do not
treat it as production-ready end-to-end encryption; see
[`docs/cryptography/cryptographic-design.md`](../docs/cryptography/cryptographic-design.md).

Incoming messages are authenticated and decrypted before storage. The client
stores message plaintext, ciphertext, pending acknowledgements, sequence
cursors, and encrypted outgoing retry payloads transactionally in IndexedDB.
Acknowledgements are sent only after the verified message and cursor have been
persisted. The message store survives reloads but is accessible to same-origin
JavaScript and is not encrypted at rest; clearing site data can make local
messages and pending retries unavailable. The sync endpoint returns only
unacknowledged deliveries, not complete historical conversation contents.

Realtime uses an authenticated `POST /auth/ws-ticket` followed by
`GET /ws?ticket=...`. A fresh, short-lived one-use ticket is obtained for each
connection; access and refresh tokens are never put in the WebSocket URL.
`server.ready` updates connection state and `message.created` payloads are
authenticated, decrypted, and persisted before acknowledgement. Disconnected
clients obtain a fresh ticket and retry with bounded exponential backoff,
then synchronize pending messages after reconnect.

Direct messages can be sent through the existing ciphertext-only API. Group
sending remains disabled because group encryption is not implemented. Sending
is unavailable if the recipient key directory is unsupported or the peer's
key has changed without explicit confirmation. No read-receipt or unread-count
API is available. Server transport acceptance is not evidence that the
recipient received or read a message.
