import { afterEach, describe, expect, it, vi } from "vitest";
import { getConversationKeyDirectory } from "./key-directory";

const apiRequestMock = vi.hoisted(() => vi.fn());
vi.mock("./client", () => ({ apiRequest: apiRequestMock }));

afterEach(() => {
  apiRequestMock.mockReset();
});

describe("conversation key directory API", () => {
  it("fetches a conversation-scoped directory through the authenticated route", async () => {
    const directory = {
      conversation_id: "conversation-id",
      requester_device_id: "requester-device",
      recipient: {
        user_id: "peer-user",
        device_id: "peer-device",
        identity_key_public: "identity-key",
        encryption_key_public: "encryption-key",
        identity_fingerprint: "sha256:identity",
        encryption_fingerprint: "sha256:encryption",
      },
    };
    apiRequestMock.mockResolvedValue(directory);

    await expect(getConversationKeyDirectory("conversation-id")).resolves.toEqual(directory);
    expect(apiRequestMock).toHaveBeenCalledWith(
      "/conversations/conversation-id/keys",
      { authenticated: true },
    );
  });
});
