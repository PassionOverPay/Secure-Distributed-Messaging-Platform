import {
  getDeviceIdentity,
  getPeerKeyTrust,
  saveDeviceIdentity,
  savePeerKeyTrust,
  type DeviceIdentity,
  type PeerKeyTrust,
} from "../../api/session-store";
import { getConversationKeyDirectory } from "../../api/key-directory";
import type { KeyDirectory, KeyDirectoryDevice } from "../../types/conversations";
import type { SyncMessage } from "../../types/messaging";

export const E2EE_PROTOCOL_VERSION = 1;
const algorithm =
  "ECDH-P256/HKDF-SHA256/AES-256-GCM/Ed25519" as const;
const utf8 = new TextEncoder();
const uuidPattern =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

interface EnvelopeFields {
  protocol_version: 1;
  algorithm: typeof algorithm;
  conversation_id: string;
  sender_user_id: string;
  sender_device_id: string;
  recipient_user_id: string;
  recipient_device_id: string;
  client_message_id: string;
  sender_identity_fingerprint: string;
  sender_encryption_fingerprint: string;
  recipient_encryption_fingerprint: string;
  sender_encryption_key_public: string;
  salt: string;
  nonce: string;
  ciphertext: string;
}

interface EncryptedEnvelope extends EnvelopeFields {
  signature: string;
}

export interface PeerKeyStatus {
  state: "first-contact" | "trusted" | "changed";
  directory: KeyDirectory;
  previousTrust?: PeerKeyTrust;
}

export class PeerKeyChangedError extends Error {
  constructor() {
    super("This contact's device keys changed. Verify the new fingerprints before continuing.");
    this.name = "PeerKeyChangedError";
  }
}

export function encodeBase64(bytes: Uint8Array): string {
  let binary = "";
  const chunkSize = 0x8000;
  for (let offset = 0; offset < bytes.length; offset += chunkSize) {
    binary += String.fromCharCode(...bytes.subarray(offset, offset + chunkSize));
  }
  return btoa(binary);
}

export function decodeBase64(value: string): Uint8Array {
  if (!value || value.length % 4 !== 0 || !/^[A-Za-z0-9+/]*={0,2}$/.test(value)) {
    throw new Error("The key directory returned invalid base64 key material.");
  }
  let binary: string;
  try {
    binary = atob(value);
  } catch {
    throw new Error("The key directory returned invalid base64 key material.");
  }
  const bytes = Uint8Array.from(binary, (character) => character.charCodeAt(0));
  if (encodeBase64(bytes) !== value) {
    throw new Error("The key directory returned non-canonical base64 key material.");
  }
  return bytes;
}

export async function fingerprint(publicKey: Uint8Array): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", asArrayBuffer(publicKey));
  return `sha256:${Array.from(new Uint8Array(digest), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("")}`;
}

export async function loadPeerKeyStatus(
  conversationId: string,
  currentUserId: string,
): Promise<PeerKeyStatus> {
  const directory = await getConversationKeyDirectory(conversationId);
  await getUsableIdentity(currentUserId, directory);
  const peer = await validateDirectory(conversationId, currentUserId, directory);
  const trust = await getPeerKeyTrust(conversationId, peer.user_id);
  if (!trust) {
    await savePeerKeyTrust(createTrustRecord(conversationId, peer));
    return { state: "first-contact", directory };
  }
  if (
    trust.deviceId !== peer.device_id ||
    trust.identityFingerprint !== peer.identity_fingerprint ||
    trust.encryptionFingerprint !== peer.encryption_fingerprint
  ) {
    return { state: "changed", directory, previousTrust: trust };
  }
  return { state: "trusted", directory };
}

export async function acknowledgePeerKeyChange(
  conversationId: string,
  currentUserId: string,
  expectedIdentityFingerprint: string,
  expectedEncryptionFingerprint: string,
): Promise<void> {
  const directory = await getConversationKeyDirectory(conversationId);
  await getUsableIdentity(currentUserId, directory);
  const peer = await validateDirectory(conversationId, currentUserId, directory);
  if (
    peer.identity_fingerprint !== expectedIdentityFingerprint ||
    peer.encryption_fingerprint !== expectedEncryptionFingerprint
  ) {
    throw new Error("The contact's keys changed again. Review the current fingerprints before confirming.");
  }
  await savePeerKeyTrust(createTrustRecord(conversationId, peer));
}

export async function encryptDirectMessage(
  identity: DeviceIdentity,
  directory: KeyDirectory,
  text: string,
  clientMessageId: string,
): Promise<Uint8Array> {
  const conversationId = normalizeUUID(directory.conversation_id);
  const senderUserId = normalizeUUID(identity.userId);
  const senderDeviceId = normalizeUUID(identity.deviceId ?? "");
  const recipientUserId = normalizeUUID(directory.recipient.user_id);
  const recipientDeviceId = normalizeUUID(directory.recipient.device_id);
  const normalizedClientMessageId = normalizeUUID(clientMessageId);
  if (!text.trim()) {
    throw new Error("Message text cannot be empty.");
  }
  validateSigningIdentity(identity);
  if (normalizeUUID(directory.requester_device_id) !== senderDeviceId) {
    throw new Error("The key directory belongs to a different authenticated device.");
  }
  const recipient = await validatePeerDevice(directory.recipient);
  const senderIdentityPublic = decodeBase64(identity.identityKeyPublic);
  const senderEncryptionPublic = decodeBase64(identity.encryptionKeyPublic);
  const senderIdentityFingerprint = await fingerprint(senderIdentityPublic);
  const senderEncryptionFingerprint = await fingerprint(senderEncryptionPublic);
  if (senderIdentityPublic.byteLength !== 32 || senderEncryptionPublic.byteLength !== 65) {
    throw new Error("The saved device public keys are invalid.");
  }

  const salt = crypto.getRandomValues(new Uint8Array(32));
  const nonce = crypto.getRandomValues(new Uint8Array(12));
  const fields: EnvelopeFields = {
    protocol_version: E2EE_PROTOCOL_VERSION,
    algorithm,
    conversation_id: conversationId,
    sender_user_id: senderUserId,
    sender_device_id: senderDeviceId,
    recipient_user_id: recipientUserId,
    recipient_device_id: recipientDeviceId,
    client_message_id: normalizedClientMessageId,
    sender_identity_fingerprint: senderIdentityFingerprint,
    sender_encryption_fingerprint: senderEncryptionFingerprint,
    recipient_encryption_fingerprint: recipient.encryption_fingerprint,
    sender_encryption_key_public: encodeBase64(senderEncryptionPublic),
    salt: encodeBase64(salt),
    nonce: encodeBase64(nonce),
    ciphertext: "",
  };
  const key = await deriveMessageKey(
    identity.encryptionPrivateKey,
    recipient.encryptionPublicKey,
    salt,
    contextBytes(fields),
  );
  const encrypted = await crypto.subtle.encrypt(
    {
      name: "AES-GCM",
      iv: asArrayBuffer(nonce),
      additionalData: asArrayBuffer(associatedData(fields)),
      tagLength: 128,
    },
    key,
    asArrayBuffer(utf8.encode(text)),
  );
  fields.ciphertext = encodeBase64(new Uint8Array(encrypted));
  const signature = await crypto.subtle.sign(
    "Ed25519",
    identity.privateKey,
    asArrayBuffer(signatureBytes(fields)),
  );
  return utf8.encode(
    JSON.stringify({
      ...fields,
      signature: encodeBase64(new Uint8Array(signature)),
    } satisfies EncryptedEnvelope),
  );
}

export async function decryptDirectMessage(
  identity: DeviceIdentity,
  directory: KeyDirectory,
  message: SyncMessage,
  currentUserId: string,
): Promise<string> {
  validateSigningIdentity(identity);
  if (message.message_type !== "content" || message.protocol_version !== E2EE_PROTOCOL_VERSION) {
    throw new Error("This message uses an unsupported encryption protocol.");
  }
  const envelope = parseEnvelope(decodeBase64(message.ciphertext));
  const conversationId = normalizeUUID(directory.conversation_id);
  const currentUser = normalizeUUID(currentUserId);
  const localDeviceId = normalizeUUID(identity.deviceId ?? "");
  const peer = await validatePeerDevice(directory.recipient);

  if (
    envelope.conversation_id !== conversationId ||
    envelope.protocol_version !== message.protocol_version ||
    envelope.sender_user_id !== normalizeUUID(message.sender_user_id) ||
    envelope.sender_device_id !== normalizeUUID(message.sender_device_id) ||
    envelope.sender_user_id !== peer.user_id ||
    envelope.sender_device_id !== peer.device_id ||
    envelope.recipient_user_id !== currentUser ||
    envelope.recipient_device_id !== localDeviceId ||
    envelope.sender_identity_fingerprint !== peer.identity_fingerprint ||
    envelope.sender_encryption_fingerprint !== peer.encryption_fingerprint ||
    envelope.recipient_encryption_fingerprint !==
      (await fingerprint(decodeBase64(identity.encryptionKeyPublic)))
  ) {
    throw new Error("The incoming message is addressed to different devices or uses untrusted keys.");
  }

  const identityPublicKey = await crypto.subtle.importKey(
    "raw",
    asArrayBuffer(decodeBase64(peer.identity_key_public)),
    { name: "Ed25519" },
    false,
    ["verify"],
  );
  const verified = await crypto.subtle.verify(
    "Ed25519",
    identityPublicKey,
    asArrayBuffer(decodeBase64(envelope.signature)),
    asArrayBuffer(signatureBytes(envelope)),
  );
  if (!verified) {
    throw new Error("The incoming message signature is invalid.");
  }

  const senderEncryptionPublic = await crypto.subtle.importKey(
    "raw",
    asArrayBuffer(decodeBase64(envelope.sender_encryption_key_public)),
    { name: "ECDH", namedCurve: "P-256" },
    false,
    [],
  );
  const salt = decodeBase64(envelope.salt);
  const nonce = decodeBase64(envelope.nonce);
  const ciphertext = decodeBase64(envelope.ciphertext);
  const key = await deriveMessageKey(
    identity.encryptionPrivateKey,
    senderEncryptionPublic,
    salt,
    contextBytes(envelope),
  );
  let plaintext: ArrayBuffer;
  try {
    plaintext = await crypto.subtle.decrypt(
      {
        name: "AES-GCM",
        iv: asArrayBuffer(nonce),
        additionalData: asArrayBuffer(associatedData(envelope)),
        tagLength: 128,
      },
      key,
      asArrayBuffer(ciphertext),
    );
  } catch {
    throw new Error("The incoming message could not be authenticated or decrypted.");
  }
  try {
    return new TextDecoder("utf-8", { fatal: true }).decode(plaintext);
  } catch {
    throw new Error("The incoming message contains invalid text.");
  }
}

export function createMessagePreparer(
  conversationId: string,
  currentUserId: string,
  conversationType: "direct" | "group",
): (message: SyncMessage) => Promise<SyncMessage & { plaintext: string; status: "received" }> {
  let contextPromise:
    | ReturnType<typeof getTrustedConversationContext>
    | undefined;
  return async (message) => {
    if (conversationType !== "direct") {
      throw new Error("Group-message decryption is not implemented. This message was not acknowledged.");
    }
    if (message.sender_user_id.toLowerCase() === currentUserId.toLowerCase()) {
      throw new Error("An outgoing message was unexpectedly delivered as an incoming message.");
    }
    contextPromise ??= getTrustedConversationContext(conversationId, currentUserId);
    const context = await contextPromise;
    const plaintext = await decryptDirectMessage(
      context.identity,
      context.directory,
      message,
      currentUserId,
    );
    return { ...message, plaintext, status: "received" };
  };
}

export async function getTrustedConversationContext(
  conversationId: string,
  currentUserId: string,
): Promise<{ identity: DeviceIdentity; directory: KeyDirectory; firstContact: boolean }> {
  const status = await loadPeerKeyStatus(conversationId, currentUserId);
  if (status.state === "changed") {
    throw new PeerKeyChangedError();
  }
  const identity = await getDeviceIdentity(currentUserId);
  if (!identity) {
    throw new Error("The local device keys are unavailable. Sign in again on this device.");
  }
  return {
    identity,
    directory: status.directory,
    firstContact: status.state === "first-contact",
  };
}

export async function validateDirectory(
  conversationId: string,
  currentUserId: string,
  directory: KeyDirectory,
): Promise<KeyDirectoryDevice> {
  if (
    normalizeUUID(directory.conversation_id) !== normalizeUUID(conversationId) ||
    !directory.requester_device_id ||
    !directory.recipient
  ) {
    throw new Error("The API returned an invalid conversation key directory.");
  }
  const peer = await validatePeerDevice(directory.recipient);
  if (peer.user_id === normalizeUUID(currentUserId)) {
    throw new Error("The conversation key directory returned the current user as recipient.");
  }
  return peer;
}

async function getUsableIdentity(
  userId: string,
  directory: KeyDirectory,
): Promise<DeviceIdentity> {
  const identity = await getDeviceIdentity(userId);
  if (
    !identity ||
    !(identity.privateKey instanceof CryptoKey) ||
    identity.privateKey.extractable ||
    !(identity.encryptionPrivateKey instanceof CryptoKey) ||
    identity.encryptionPrivateKey.extractable ||
    !identity.encryptionKeyPublic
  ) {
    throw new Error("Local device encryption keys are unavailable. Sign out and sign in again to initialize this device.");
  }
  if (identity.userId.toLowerCase() !== userId.toLowerCase()) {
    throw new Error("The saved device keys belong to a different account.");
  }
  validateSigningIdentity(identity);
  const encryptionPublic = decodeBase64(identity.encryptionKeyPublic);
  if (encryptionPublic.byteLength !== 65) {
    throw new Error("The saved device encryption public key is invalid.");
  }
  await crypto.subtle.importKey(
    "raw",
    asArrayBuffer(encryptionPublic),
    { name: "ECDH", namedCurve: "P-256" },
    false,
    [],
  );
  if (identity.deviceId && identity.deviceId.toLowerCase() !== directory.requester_device_id.toLowerCase()) {
    throw new Error("The saved keys belong to a different device session.");
  }
  if (!identity.deviceId) {
    const updated = { ...identity, deviceId: directory.requester_device_id };
    await saveDeviceIdentity(updated);
    return updated;
  }
  return identity;
}

function validateSigningIdentity(identity: DeviceIdentity): void {
  if (
    !(identity.privateKey instanceof CryptoKey) ||
    identity.privateKey.extractable ||
    identity.privateKey.algorithm.name !== "Ed25519" ||
    !identity.privateKey.usages.includes("sign") ||
    !(identity.encryptionPrivateKey instanceof CryptoKey) ||
    identity.encryptionPrivateKey.extractable ||
    identity.encryptionPrivateKey.algorithm.name !== "ECDH" ||
    (identity.encryptionPrivateKey.algorithm as EcKeyAlgorithm).namedCurve !== "P-256" ||
    !identity.encryptionPrivateKey.usages.includes("deriveBits")
  ) {
    throw new Error("The saved device keys cannot be used for secure messaging.");
  }
}

async function validatePeerDevice(device: KeyDirectoryDevice): Promise<{
  user_id: string;
  device_id: string;
  identity_key_public: string;
  encryption_key_public: string;
  identity_fingerprint: string;
  encryption_fingerprint: string;
  encryptionPublicKey: CryptoKey;
}> {
  const userId = normalizeUUID(device.user_id);
  const deviceId = normalizeUUID(device.device_id);
  const identityPublicKey = decodeBase64(device.identity_key_public);
  const encryptionPublicKeyBytes = decodeBase64(device.encryption_key_public);
  if (identityPublicKey.byteLength !== 32 || encryptionPublicKeyBytes.byteLength !== 65) {
    throw new Error("The key directory returned a public key with an invalid size.");
  }
  const identityFingerprint = await fingerprint(identityPublicKey);
  const encryptionFingerprint = await fingerprint(encryptionPublicKeyBytes);
  if (
    identityFingerprint !== device.identity_fingerprint ||
    encryptionFingerprint !== device.encryption_fingerprint
  ) {
    throw new Error("The key directory fingerprint does not match its public key.");
  }
  const encryptionPublicKey = await crypto.subtle.importKey(
    "raw",
    asArrayBuffer(encryptionPublicKeyBytes),
    { name: "ECDH", namedCurve: "P-256" },
    false,
    [],
  );
  await crypto.subtle.importKey(
    "raw",
    asArrayBuffer(identityPublicKey),
    { name: "Ed25519" },
    false,
    ["verify"],
  );
  return {
    user_id: userId,
    device_id: deviceId,
    identity_key_public: device.identity_key_public,
    encryption_key_public: device.encryption_key_public,
    identity_fingerprint: identityFingerprint,
    encryption_fingerprint: encryptionFingerprint,
    encryptionPublicKey,
  };
}

function createTrustRecord(
  conversationId: string,
  peer: Pick<
    KeyDirectoryDevice,
    "user_id" | "device_id" | "identity_fingerprint" | "encryption_fingerprint"
  >,
): PeerKeyTrust {
  return {
    id: `trust:${conversationId}:${peer.user_id}`,
    conversationId,
    userId: peer.user_id,
    deviceId: peer.device_id,
    identityFingerprint: peer.identity_fingerprint,
    encryptionFingerprint: peer.encryption_fingerprint,
  };
}

async function deriveMessageKey(
  privateKey: CryptoKey,
  peerPublicKey: CryptoKey,
  salt: Uint8Array,
  context: Uint8Array,
): Promise<CryptoKey> {
  const sharedSecret = await crypto.subtle.deriveBits(
    { name: "ECDH", public: peerPublicKey },
    privateKey,
    256,
  );
  const secretBytes = new Uint8Array(sharedSecret);
  const hkdfKey = await crypto.subtle.importKey(
    "raw",
    asArrayBuffer(secretBytes),
    "HKDF",
    false,
    ["deriveKey"],
  );
  secretBytes.fill(0);
  return crypto.subtle.deriveKey(
    {
      name: "HKDF",
      hash: "SHA-256",
      salt: asArrayBuffer(salt),
      info: asArrayBuffer(domainSeparated("notwhatsapp-e2ee-v1/hkdf", context)),
    },
    hkdfKey,
    { name: "AES-GCM", length: 256 },
    false,
    ["encrypt", "decrypt"],
  );
}

function contextBytes(fields: EnvelopeFields): Uint8Array {
  return utf8.encode(
    JSON.stringify([
      "notwhatsapp-e2ee-v1",
      fields.conversation_id,
      fields.sender_user_id,
      fields.sender_device_id,
      fields.recipient_user_id,
      fields.recipient_device_id,
      fields.client_message_id,
      fields.sender_identity_fingerprint,
      fields.sender_encryption_fingerprint,
      fields.recipient_encryption_fingerprint,
    ]),
  );
}

function associatedData(fields: EnvelopeFields): Uint8Array {
  return domainSeparated("notwhatsapp-e2ee-v1/aad", contextBytes(fields));
}

function signatureBytes(fields: EnvelopeFields): Uint8Array {
  return domainSeparated(
    "notwhatsapp-e2ee-v1/signature",
    utf8.encode(
      JSON.stringify([
        fields.protocol_version,
        fields.algorithm,
        fields.conversation_id,
        fields.sender_user_id,
        fields.sender_device_id,
        fields.recipient_user_id,
        fields.recipient_device_id,
        fields.client_message_id,
        fields.sender_identity_fingerprint,
        fields.sender_encryption_fingerprint,
        fields.recipient_encryption_fingerprint,
        fields.sender_encryption_key_public,
        fields.salt,
        fields.nonce,
        fields.ciphertext,
      ]),
    ),
  );
}

function domainSeparated(domain: string, value: Uint8Array): Uint8Array {
  const prefix = utf8.encode(`${domain}\0`);
  const result = new Uint8Array(prefix.length + value.length);
  result.set(prefix);
  result.set(value, prefix.length);
  return result;
}

function asArrayBuffer(value: Uint8Array): ArrayBuffer {
  const buffer = new ArrayBuffer(value.byteLength);
  new Uint8Array(buffer).set(value);
  return buffer;
}

function parseEnvelope(bytes: Uint8Array): EncryptedEnvelope {
  let raw: string;
  let parsed: unknown;
  try {
    raw = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    parsed = JSON.parse(raw);
  } catch {
    throw new Error("The incoming message is not a valid encrypted envelope.");
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new Error("The incoming message is not a valid encrypted envelope.");
  }
  const record = parsed as Record<string, unknown>;
  const fields: EnvelopeFields = {
    protocol_version: record.protocol_version as 1,
    algorithm: record.algorithm as typeof algorithm,
    conversation_id: record.conversation_id as string,
    sender_user_id: record.sender_user_id as string,
    sender_device_id: record.sender_device_id as string,
    recipient_user_id: record.recipient_user_id as string,
    recipient_device_id: record.recipient_device_id as string,
    client_message_id: record.client_message_id as string,
    sender_identity_fingerprint: record.sender_identity_fingerprint as string,
    sender_encryption_fingerprint: record.sender_encryption_fingerprint as string,
    recipient_encryption_fingerprint: record.recipient_encryption_fingerprint as string,
    sender_encryption_key_public: record.sender_encryption_key_public as string,
    salt: record.salt as string,
    nonce: record.nonce as string,
    ciphertext: record.ciphertext as string,
  };
  const envelope: EncryptedEnvelope = {
    ...fields,
    signature: record.signature as string,
  };
  const requiredKeys = [
    "protocol_version",
    "algorithm",
    "conversation_id",
    "sender_user_id",
    "sender_device_id",
    "recipient_user_id",
    "recipient_device_id",
    "client_message_id",
    "sender_identity_fingerprint",
    "sender_encryption_fingerprint",
    "recipient_encryption_fingerprint",
    "sender_encryption_key_public",
    "salt",
    "nonce",
    "ciphertext",
    "signature",
  ];
  if (
    Object.keys(record).length !== requiredKeys.length ||
    requiredKeys.some((key) => !Object.prototype.hasOwnProperty.call(record, key)) ||
    !validEnvelope(envelope) ||
    JSON.stringify(envelope) !== raw
  ) {
    throw new Error("The incoming message envelope is malformed or non-canonical.");
  }
  return envelope;
}

function validEnvelope(envelope: EncryptedEnvelope): boolean {
  try {
    normalizeUUID(envelope.conversation_id);
    normalizeUUID(envelope.sender_user_id);
    normalizeUUID(envelope.sender_device_id);
    normalizeUUID(envelope.recipient_user_id);
    normalizeUUID(envelope.recipient_device_id);
    normalizeUUID(envelope.client_message_id);
    return (
      envelope.protocol_version === E2EE_PROTOCOL_VERSION &&
      envelope.algorithm === algorithm &&
      [envelope.sender_identity_fingerprint, envelope.sender_encryption_fingerprint,
        envelope.recipient_encryption_fingerprint].every((value) =>
        /^sha256:[0-9a-f]{64}$/.test(value),
      ) &&
      decodeBase64(envelope.sender_encryption_key_public).byteLength === 65 &&
      decodeBase64(envelope.salt).byteLength === 32 &&
      decodeBase64(envelope.nonce).byteLength === 12 &&
      decodeBase64(envelope.ciphertext).byteLength >= 16 &&
      decodeBase64(envelope.signature).byteLength === 64
    );
  } catch {
    return false;
  }
}

function normalizeUUID(value: string): string {
  if (!uuidPattern.test(value)) {
    throw new Error("The message contains an invalid device or conversation identifier.");
  }
  return value.toLowerCase();
}
