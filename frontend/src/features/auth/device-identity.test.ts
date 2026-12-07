// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { DeviceIdentity } from "../../api/session-store";
import { getOrCreateDeviceIdentity } from "./device-identity";

const sessionStoreMocks = vi.hoisted(() => ({
  getDeviceIdentity: vi.fn(),
  saveDeviceIdentity: vi.fn(),
}));

vi.mock("../../api/session-store", () => sessionStoreMocks);

function encodeBase64(value: ArrayBuffer): string {
  let binary = "";
  for (const byte of new Uint8Array(value)) {
    binary += String.fromCharCode(byte);
  }
  return btoa(binary);
}

async function createLegacyIdentity(): Promise<DeviceIdentity> {
  const keyPair = await crypto.subtle.generateKey(
    { name: "Ed25519" },
    false,
    ["sign", "verify"],
  );
  const identityKeyPublic = encodeBase64(
    await crypto.subtle.exportKey("raw", keyPair.publicKey),
  );
  return {
    id: "device:user-1",
    userId: "user-1",
    privateKey: keyPair.privateKey,
    identityKeyPublic,
    encryptionPrivateKey: undefined as never,
    encryptionKeyPublic: undefined as never,
    registrationId: 7,
    deviceName: "Legacy browser",
  };
}

beforeEach(() => {
  sessionStoreMocks.getDeviceIdentity.mockReset();
  sessionStoreMocks.saveDeviceIdentity.mockReset().mockResolvedValue(undefined);
});

describe("device identity upgrade", () => {
  it("adds an encryption key to a legacy identity without replacing its signing identity", async () => {
    const legacy = await createLegacyIdentity();
    sessionStoreMocks.getDeviceIdentity.mockResolvedValue(legacy);

    const upgraded = await getOrCreateDeviceIdentity("user-1");

    expect(upgraded.privateKey).toBe(legacy.privateKey);
    expect(upgraded.identityKeyPublic).toBe(legacy.identityKeyPublic);
    expect(upgraded.identityVersion).toBe(2);
    expect(upgraded.encryptionPrivateKey.algorithm.name).toBe("ECDH");
    expect(upgraded.encryptionPrivateKey.extractable).toBe(false);
    expect(sessionStoreMocks.saveDeviceIdentity).toHaveBeenCalledWith(upgraded);
  });

  it("refuses to replace encryption keys missing from a versioned identity", async () => {
    const identity = await createLegacyIdentity();
    sessionStoreMocks.getDeviceIdentity.mockResolvedValue({
      ...identity,
      identityVersion: 2,
    });

    await expect(getOrCreateDeviceIdentity("user-1")).rejects.toThrow(
      "saved encryption key is missing",
    );
    expect(sessionStoreMocks.saveDeviceIdentity).not.toHaveBeenCalled();
  });

  it("rejects a versioned encryption key pair whose public key does not match", async () => {
    const identity = await createLegacyIdentity();
    const privatePair = await crypto.subtle.generateKey(
      { name: "ECDH", namedCurve: "P-256" },
      false,
      ["deriveBits"],
    );
    const differentPair = await crypto.subtle.generateKey(
      { name: "ECDH", namedCurve: "P-256" },
      false,
      ["deriveBits"],
    );
    if (!("privateKey" in privatePair) || !("publicKey" in differentPair)) {
      throw new Error("The runtime did not create an ECDH key pair.");
    }
    sessionStoreMocks.getDeviceIdentity.mockResolvedValue({
      ...identity,
      encryptionPrivateKey: privatePair.privateKey,
      encryptionKeyPublic: encodeBase64(
        await crypto.subtle.exportKey("raw", differentPair.publicKey),
      ),
      identityVersion: 2,
    });

    await expect(getOrCreateDeviceIdentity("user-1")).rejects.toThrow(
      "saved encryption key is invalid",
    );
    expect(sessionStoreMocks.saveDeviceIdentity).not.toHaveBeenCalled();
  });
});
