// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { DeviceIdentity } from "../../api/session-store";
import type { KeyDirectory, KeyDirectoryDevice } from "../../types/conversations";
import type { SyncMessage } from "../../types/messaging";
import {
  decodeBase64,
  decryptDirectMessage,
  encodeBase64,
  encryptDirectMessage,
  fingerprint,
} from "./e2ee";

const aliceId = "00000000-0000-4000-8000-000000000001";
const bobId = "00000000-0000-4000-8000-000000000002";
const aliceDeviceId = "00000000-0000-4000-8000-000000000003";
const bobDeviceId = "00000000-0000-4000-8000-000000000004";
const conversationId = "00000000-0000-4000-8000-000000000005";
const clientMessageId = "00000000-0000-4000-8000-000000000006";

interface TestDevice {
  identity: DeviceIdentity;
  publicInfo: KeyDirectoryDevice;
}

async function createDevice(
  userId: string,
  deviceId: string,
): Promise<TestDevice> {
  const identityPair = await crypto.subtle.generateKey(
    { name: "Ed25519" },
    false,
    ["sign", "verify"],
  );
  const encryptionPair = await crypto.subtle.generateKey(
    { name: "ECDH", namedCurve: "P-256" },
    false,
    ["deriveBits"],
  );
  const identityPublic = new Uint8Array(
    await crypto.subtle.exportKey("raw", identityPair.publicKey),
  );
  const encryptionPublic = new Uint8Array(
    await crypto.subtle.exportKey("raw", encryptionPair.publicKey),
  );
  const identityKeyPublic = encodeBase64(identityPublic);
  const encryptionKeyPublic = encodeBase64(encryptionPublic);
  const publicInfo: KeyDirectoryDevice = {
    user_id: userId,
    device_id: deviceId,
    identity_key_public: identityKeyPublic,
    encryption_key_public: encryptionKeyPublic,
    identity_fingerprint: await fingerprint(identityPublic),
    encryption_fingerprint: await fingerprint(encryptionPublic),
  };
  return {
    identity: {
      id: `device:${userId}`,
      userId,
      deviceId,
      privateKey: identityPair.privateKey,
      identityKeyPublic,
      encryptionPrivateKey: encryptionPair.privateKey,
      encryptionKeyPublic,
      registrationId: 1,
      deviceName: "test",
    },
    publicInfo,
  };
}

function directory(requesterDeviceId: string, recipient: KeyDirectoryDevice): KeyDirectory {
  return {
    conversation_id: conversationId,
    requester_device_id: requesterDeviceId,
    recipient,
  };
}

describe("direct-message encryption", () => {
  it("encrypts, signs, and decrypts canonical content only for the bound conversation devices", async () => {
    const alice = await createDevice(aliceId, aliceDeviceId);
    const bob = await createDevice(bobId, bobDeviceId);
    const encrypted = await encryptDirectMessage(
      alice.identity,
      directory(aliceDeviceId, bob.publicInfo),
      "private message text",
      clientMessageId,
    );
    const serialized = new TextDecoder().decode(encrypted);
    expect(serialized).not.toContain("private message text");

    const incoming: SyncMessage = {
      id: "00000000-0000-4000-8000-000000000007",
      conversation_id: conversationId,
      sequence_number: 1,
      sender_user_id: aliceId,
      sender_device_id: aliceDeviceId,
      ciphertext: encodeBase64(encrypted),
      message_type: "content",
      protocol_version: 1,
      created_at: "2026-12-01T10:00:00Z",
    };
    await expect(
      decryptDirectMessage(
        bob.identity,
        directory(bobDeviceId, alice.publicInfo),
        incoming,
        bobId,
      ),
    ).resolves.toBe("private message text");

    await expect(
      decryptDirectMessage(
        bob.identity,
        { ...directory(bobDeviceId, alice.publicInfo), conversation_id: aliceId },
        incoming,
        bobId,
      ),
    ).rejects.toThrow("different devices or uses untrusted keys");
  });

  it("rejects a modified signed ciphertext and non-canonical JSON", async () => {
    const alice = await createDevice(aliceId, aliceDeviceId);
    const bob = await createDevice(bobId, bobDeviceId);
    const encrypted = await encryptDirectMessage(
      alice.identity,
      directory(aliceDeviceId, bob.publicInfo),
      "tamper check",
      clientMessageId,
    );
    const message: SyncMessage = {
      id: "00000000-0000-4000-8000-000000000008",
      conversation_id: conversationId,
      sequence_number: 2,
      sender_user_id: aliceId,
      sender_device_id: aliceDeviceId,
      ciphertext: encodeBase64(encrypted),
      message_type: "content",
      protocol_version: 1,
      created_at: "2026-12-01T10:01:00Z",
    };
    const envelope = JSON.parse(new TextDecoder().decode(encrypted)) as {
      ciphertext: string;
      [key: string]: string | number;
    };
    const changedCiphertext = decodeBase64(envelope.ciphertext);
    changedCiphertext[0] ^= 0xff;
    envelope.ciphertext = encodeBase64(changedCiphertext);
    const tampered = new TextEncoder().encode(JSON.stringify(envelope));
    await expect(
      decryptDirectMessage(
        bob.identity,
        directory(bobDeviceId, alice.publicInfo),
        { ...message, ciphertext: encodeBase64(tampered) },
        bobId,
      ),
    ).rejects.toThrow("signature is invalid");

    await expect(
      decryptDirectMessage(
        bob.identity,
        directory(bobDeviceId, alice.publicInfo),
        { ...message, ciphertext: encodeBase64(new TextEncoder().encode(` ${new TextDecoder().decode(encrypted)}`)) },
        bobId,
      ),
    ).rejects.toThrow("malformed or non-canonical");
  });

  it("decodes only canonical base64 key material", () => {
    expect(decodeBase64("AQID")).toEqual(new Uint8Array([1, 2, 3]));
    expect(() => decodeBase64("AQI")).toThrow("invalid base64");
  });
});
