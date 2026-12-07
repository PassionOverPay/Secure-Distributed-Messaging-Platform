import { describe, expect, it, vi } from "vitest";
import {
  createConversation,
  getConversation,
  listConversations,
} from "./conversations";
import type { Conversation } from "../types/conversations";

const apiRequestMock = vi.hoisted(() => vi.fn());
vi.mock("./client", () => ({ apiRequest: apiRequestMock }));

const conversation: Conversation = {
  id: "00000000-0000-4000-8000-000000000010",
  type: "direct",
  created_by: "00000000-0000-4000-8000-000000000001",
  created_at: "2026-12-01T10:00:00Z",
  group_epoch: 0,
  last_message_seq: 0,
  participants: [
    { user_id: "00000000-0000-4000-8000-000000000001", role: "owner" },
    { user_id: "00000000-0000-4000-8000-000000000002", role: "member" },
  ],
};

describe("conversation API", () => {
  it("uses the authenticated conversation endpoint contracts", async () => {
    apiRequestMock.mockResolvedValueOnce([conversation]);
    await expect(listConversations()).resolves.toEqual([conversation]);
    expect(apiRequestMock).toHaveBeenLastCalledWith("/conversations", {
      authenticated: true,
    });

    apiRequestMock.mockResolvedValueOnce(conversation);
    await expect(
      createConversation({
        type: "direct",
        participant_ids: ["00000000-0000-4000-8000-000000000002"],
      }),
    ).resolves.toEqual(conversation);
    expect(apiRequestMock).toHaveBeenLastCalledWith("/conversations", {
      method: "POST",
      body: {
        type: "direct",
        participant_ids: ["00000000-0000-4000-8000-000000000002"],
      },
      authenticated: true,
    });

    apiRequestMock.mockResolvedValueOnce(conversation);
    await expect(getConversation(conversation.id)).resolves.toEqual(conversation);
    expect(apiRequestMock).toHaveBeenLastCalledWith(
      `/conversations/${conversation.id}`,
      { authenticated: true },
    );
  });
});
