import { afterEach, describe, expect, it, vi } from "vitest";
import {
  acknowledgeMessages,
  createClientMessageId,
  createWebSocketTicket,
  submitMessage,
  syncMessages,
} from "./messages";

const apiRequestMock = vi.hoisted(() => vi.fn());
vi.mock("./client", () => ({ apiRequest: apiRequestMock }));

afterEach(() => {
  vi.unstubAllGlobals();
  apiRequestMock.mockReset();
});

describe("message API", () => {
  it("uses a unique UUID and the backend ciphertext submission contract", async () => {
    const uuid = vi.fn()
      .mockReturnValueOnce("00000000-0000-4000-8000-000000000001")
      .mockReturnValueOnce("00000000-0000-4000-8000-000000000002");
    vi.stubGlobal("crypto", { randomUUID: uuid });
    const response = {
      id: "00000000-0000-4000-8000-000000000003",
      conversation_id: "conversation-id",
      client_message_id: "00000000-0000-4000-8000-000000000001",
      sequence_number: 1,
      created_at: "2026-12-01T10:00:00Z",
    };
    apiRequestMock.mockResolvedValue(response);

    const firstId = createClientMessageId();
    const secondId = createClientMessageId();
    expect(firstId).not.toBe(secondId);
    await submitMessage("conversation-id", {
      client_message_id: firstId,
      ciphertext: new Uint8Array([0x41, 0x42]),
      recipient_device_ids: ["device-id"],
      protocol_version: 1,
    });

    expect(apiRequestMock).toHaveBeenCalledWith(
      "/conversations/conversation-id/messages",
      {
        method: "POST",
        body: {
          client_message_id: firstId,
          message_type: "content",
          ciphertext: "QUI=",
          sender_key_id: null,
          group_epoch: null,
          recipient_device_id: null,
          recipient_device_ids: ["device-id"],
          protocol_version: 1,
        },
        authenticated: true,
      },
    );
  });

  it("requests sync pages and acknowledges using the backend query and body fields", async () => {
    apiRequestMock.mockResolvedValueOnce({
      messages: [],
      next_cursor: 8,
      has_more: false,
    });
    await syncMessages("conversation-id", 5, 25);
    expect(apiRequestMock).toHaveBeenLastCalledWith(
      "/conversations/conversation-id/messages/sync?after_seq=5&limit=25",
      { authenticated: true },
    );

    apiRequestMock.mockResolvedValueOnce({
      acknowledged_count: 1,
      acknowledged_message_ids: ["message-id"],
    });
    await acknowledgeMessages("conversation-id", ["message-id"]);
    expect(apiRequestMock).toHaveBeenLastCalledWith(
      "/conversations/conversation-id/messages/ack",
      {
        method: "POST",
        body: { message_ids: ["message-id"] },
        authenticated: true,
      },
    );
  });

  it("gets a fresh ticket through the authenticated ticket endpoint", async () => {
    apiRequestMock.mockResolvedValue({
      ticket: "single-use-ticket",
      expires_at: "2026-12-01T10:00:30Z",
    });
    await expect(createWebSocketTicket()).resolves.toMatchObject({
      ticket: "single-use-ticket",
    });
    expect(apiRequestMock).toHaveBeenCalledWith("/auth/ws-ticket", {
      method: "POST",
      authenticated: true,
    });
  });
});
