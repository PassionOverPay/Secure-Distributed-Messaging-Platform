import {
  getDeviceIdentity,
  saveDeviceIdentity,
  type DeviceIdentity,
} from "../../api/session-store";

function encodeBase64(value: ArrayBuffer): string {
  let binary = "";
  for (const byte of new Uint8Array(value)) {
    binary += String.fromCharCode(byte);
  }
  return btoa(binary);
}

export async function getOrCreateDeviceIdentity(
  userId: string,
): Promise<DeviceIdentity> {
  if (!globalThis.crypto?.subtle) {
    throw new Error("This browser does not support secure device-key creation.");
  }
  const existing = await getDeviceIdentity(userId);
  if (existing) {
    if (
      typeof CryptoKey === "undefined" ||
      !(existing.privateKey instanceof CryptoKey) ||
      existing.privateKey.extractable ||
      !existing.identityKeyPublic ||
      existing.privateKey.algorithm.name !== "Ed25519" ||
      !existing.privateKey.usages.includes("sign") ||
      !Number.isSafeInteger(existing.registrationId) ||
      existing.registrationId <= 0
    ) {
      throw new Error("The saved device identity is invalid. Keep browser data and contact support before re-enrolling.");
    }
    try {
      if (!(await verifyIdentityKeyPair(existing))) {
        throw new Error("key mismatch");
      }
    } catch {
      throw new Error("The saved device identity key is invalid. Do not clear browser data or register a replacement device.");
    }
    const hasEncryptionPrivateKey = existing.encryptionPrivateKey !== undefined;
    const hasEncryptionPublicKey = existing.encryptionKeyPublic !== undefined;
    if (hasEncryptionPrivateKey !== hasEncryptionPublicKey) {
      throw new Error("The saved encryption key is incomplete. This device cannot decrypt its existing messages; keep browser data and contact support before re-enrolling.");
    }
    if (!hasEncryptionPrivateKey && existing.identityVersion !== undefined) {
      throw new Error("The saved encryption key is missing. Do not clear browser data or register a replacement device; this device cannot decrypt its existing messages.");
    }
    if (hasEncryptionPrivateKey) {
      if (
        existing.identityVersion !== 2 ||
        !(existing.encryptionPrivateKey instanceof CryptoKey) ||
        existing.encryptionPrivateKey.extractable ||
        existing.encryptionPrivateKey.algorithm.name !== "ECDH" ||
        (existing.encryptionPrivateKey.algorithm as EcKeyAlgorithm).namedCurve !== "P-256" ||
        !existing.encryptionPrivateKey.usages.includes("deriveBits") ||
        !existing.encryptionKeyPublic
      ) {
        throw new Error("The saved encryption key is invalid. This device cannot decrypt its existing messages; keep browser data and contact support before re-enrolling.");
      }
      try {
        if (!(await verifyEncryptionKeyPair(existing))) {
          throw new Error("key mismatch");
        }
      } catch {
        throw new Error("The saved encryption key is invalid. This device cannot decrypt its existing messages; keep browser data and contact support before re-enrolling.");
      }
      return existing;
    }
    const encryption = await createEncryptionKeyPair();
    const upgraded: DeviceIdentity = {
      ...existing,
      encryptionPrivateKey: encryption.privateKey,
      encryptionKeyPublic: encryption.publicKey,
      identityVersion: 2,
    };
    await saveDeviceIdentity(upgraded);
    return upgraded;
  }
  let keyPair: CryptoKeyPair;
  try {
    const generatedKey = await crypto.subtle.generateKey(
      { name: "Ed25519" },
      false,
      ["sign", "verify"],
    );
    if (!("privateKey" in generatedKey) || !("publicKey" in generatedKey)) {
      throw new Error("The browser did not return an asymmetric key pair.");
    }
    keyPair = generatedKey;
  } catch {
    throw new Error("This browser could not create the required Ed25519 device key.");
  }

  let identityKeyPublic: string;
  try {
    identityKeyPublic = encodeBase64(
      await crypto.subtle.exportKey("raw", keyPair.publicKey),
    );
  } catch {
    throw new Error("This browser could not export the public device key.");
  }

  const encryption = await createEncryptionKeyPair();
  const registrationID = new Uint32Array(1);
  crypto.getRandomValues(registrationID);
  const identity: DeviceIdentity = {
    id: `device:${userId}`,
    userId,
    privateKey: keyPair.privateKey,
    identityKeyPublic,
    encryptionPrivateKey: encryption.privateKey,
    encryptionKeyPublic: encryption.publicKey,
    identityVersion: 2,
    registrationId: (registrationID[0] % 0x7fffffff) + 1,
    deviceName: "notWhatsapp Web Browser",
  };
  await saveDeviceIdentity(identity);
  return identity;
}

async function createEncryptionKeyPair(): Promise<{
  privateKey: CryptoKey;
  publicKey: string;
}> {
  if (!globalThis.crypto?.subtle) {
    throw new Error("This browser does not support secure device-key creation.");
  }
  try {
    const generated = await crypto.subtle.generateKey(
      { name: "ECDH", namedCurve: "P-256" },
      false,
      ["deriveBits"],
    );
    if (!("privateKey" in generated) || !("publicKey" in generated)) {
      throw new Error("The browser did not return an ECDH key pair.");
    }
    const publicKey = await crypto.subtle.exportKey("raw", generated.publicKey);
    if (publicKey.byteLength !== 65 || new Uint8Array(publicKey)[0] !== 4) {
      throw new Error("The browser returned an invalid P-256 public key.");
    }
    return {
      privateKey: generated.privateKey,
      publicKey: encodeBase64(publicKey),
    };
  } catch {
    throw new Error("This browser could not create the required P-256 encryption key.");
  }
}

async function verifyIdentityKeyPair(identity: DeviceIdentity): Promise<boolean> {
  const publicBytes = decodeBase64(identity.identityKeyPublic);
  if (publicBytes.byteLength !== 32) {
    return false;
  }
  const publicKey = await crypto.subtle.importKey(
    "raw",
    asArrayBuffer(publicBytes),
    { name: "Ed25519" },
    false,
    ["verify"],
  );
  const challenge = crypto.getRandomValues(new Uint8Array(32));
  const signature = await crypto.subtle.sign(
    "Ed25519",
    identity.privateKey,
    asArrayBuffer(challenge),
  );
  return crypto.subtle.verify(
    "Ed25519",
    publicKey,
    signature,
    asArrayBuffer(challenge),
  );
}

async function verifyEncryptionKeyPair(identity: DeviceIdentity): Promise<boolean> {
  const publicBytes = decodeBase64(identity.encryptionKeyPublic);
  if (publicBytes.byteLength !== 65 || publicBytes[0] !== 4) {
    return false;
  }
  const publicKey = await crypto.subtle.importKey(
    "raw",
    asArrayBuffer(publicBytes),
    { name: "ECDH", namedCurve: "P-256" },
    false,
    [],
  );
  const ephemeral = await crypto.subtle.generateKey(
    { name: "ECDH", namedCurve: "P-256" },
    false,
    ["deriveBits"],
  );
  if (!("privateKey" in ephemeral) || !("publicKey" in ephemeral)) {
    return false;
  }
  const fromPrivateKey = await crypto.subtle.deriveBits(
    { name: "ECDH", public: ephemeral.publicKey },
    identity.encryptionPrivateKey,
    256,
  );
  const fromPublicKey = await crypto.subtle.deriveBits(
    { name: "ECDH", public: publicKey },
    ephemeral.privateKey,
    256,
  );
  const left = new Uint8Array(fromPrivateKey);
  const right = new Uint8Array(fromPublicKey);
  return left.every((byte, index) => byte === right[index]);
}

function decodeBase64(value: string): Uint8Array {
  const binary = atob(value);
  const bytes = Uint8Array.from(binary, (character) => character.charCodeAt(0));
  if (btoa(binary) !== value) {
    throw new Error("Invalid base64 key material.");
  }
  return bytes;
}

function asArrayBuffer(value: Uint8Array): ArrayBuffer {
  const buffer = new ArrayBuffer(value.byteLength);
  new Uint8Array(buffer).set(value);
  return buffer;
}
