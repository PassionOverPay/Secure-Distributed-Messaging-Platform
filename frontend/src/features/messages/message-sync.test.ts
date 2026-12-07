import { describe, expect, it, vi } from "vitest";
import type {
  AcknowledgementResult,
  SyncMessage,
  SyncPage,
} from "../../types/messaging";
import type {
  ConversationSyncState,
  MessagePersistence,
  PendingSubmission,
  PersistedMessage,
} from "./message-store";
import { syncPendingMessages } from "./message-sync";

const conversationId = "conversation-id";

function message(id: string, sequence: number): SyncMessage {
  return {
    id,
    conversation_id: conversationId,
    sequence_number: sequence,
    sender_user_id: "sender-id",
    sender_device_id: "sender-device",
    ciphertext: "Y2lwaGVydGV4dA==",
    message_type: "content",
    protocol_version: 1,
    created_at: "2026-12-01T10:00:00Z",
  };
}

function memoryPersistence(
  initial: SyncMessage[] = [],
  pendingAcknowledgementIds: string[] = [],
): MessagePersistence {
  const stored = new Map<string, PersistedMessage>(
    initial.map((item) => [item.id, item as PersistedMessage]),
  );
  const submissions = new Map<string, PendingSubmission>();
  const state: ConversationSyncState = {
    conversationId,
    cursor: 0,
    pendingAcknowledgementIds,
  };
  return {
    getState: vi.fn(async () => ({
      ...state,
      pendingAcknowledgementIds: [...state.pendingAcknowledgementIds],
    })),
    listMessages: vi.fn(async () =>
      [...stored.values()].sort(
        (left, right) => left.sequence_number - right.sequence_number,
      ),
    ),
    persistSyncPage: vi.fn(async (_id: string, page: SyncPage, prepared: PersistedMessage[]) => {
      prepared.forEach((item) => stored.set(item.id, item));
      state.cursor = Math.max(state.cursor, page.next_cursor);
      state.pendingAcknowledgementIds = [
        ...new Set([
          ...state.pendingAcknowledgementIds,
          ...prepared.map((item) => item.id),
        ]),
      ];
    }),
    persistRealtimeMessage: vi.fn(async (item: PersistedMessage) => {
      if (!stored.has(item.id)) {
        stored.set(item.id, item);
        state.pendingAcknowledgementIds.push(item.id);
      }
    }),
    persistPreparedMessages: vi.fn(async (_id: string, prepared: PersistedMessage[]) => {
      prepared.forEach((item) => stored.set(item.id, item));
    }),
    persistRejectedMessage: vi.fn(async (item: SyncMessage, displayError: string) => {
      stored.set(item.id, { ...item, displayError });
    }),
    getPendingSubmission: vi.fn(async (_id: string, clientMessageId: string) =>
      submissions.get(clientMessageId),
    ),
    listPendingSubmissions: vi.fn(async () => [...submissions.values()]),
    savePendingSubmission: vi.fn(async (submission: PendingSubmission) => {
      submissions.set(submission.clientMessageId, submission);
    }),
    persistOutgoingMessage: vi.fn(async (
      _id: string,
      clientMessageId: string,
      item: PersistedMessage,
    ) => {
      stored.set(item.id, item);
      submissions.delete(clientMessageId);
    }),
    removePendingAcknowledgements: vi.fn(
      async (_id: string, ids: string[]) => {
        const acknowledged = new Set(ids);
        state.pendingAcknowledgementIds =
          state.pendingAcknowledgementIds.filter((id) => !acknowledged.has(id));
      },
    ),
  };
}

function successfulAck(ids: string[]): AcknowledgementResult {
  return {
    acknowledged_count: ids.length,
    acknowledged_message_ids: ids,
  };
}

describe("message synchronization", () => {
  const prepare = async (item: SyncMessage): Promise<PersistedMessage> => ({
    ...item,
    plaintext: `decrypted:${item.id}`,
    status: "received",
  });

  it("persists each page before ACK, paginates with the returned cursor, and orders messages", async () => {
    const persistence = memoryPersistence();
    const calls: string[] = [];
    const transport = {
      sync: vi
        .fn()
        .mockResolvedValueOnce({
          messages: [message("message-1", 1), message("message-2", 2)],
          next_cursor: 2,
          has_more: true,
        })
        .mockResolvedValueOnce({
          messages: [message("message-3", 3)],
          next_cursor: 3,
          has_more: false,
        }),
      acknowledge: vi.fn(async (_id: string, ids: string[]) => {
        expect(persistence.persistSyncPage).toHaveBeenCalled();
        calls.push(`ack:${ids.join(",")}`);
        return successfulAck(ids);
      }),
    };

    const messages = await syncPendingMessages(
      conversationId,
      persistence,
      prepare,
      transport,
    );

    expect(transport.sync.mock.calls).toEqual([
      [conversationId, 0, 100],
      [conversationId, 2, 100],
    ]);
    expect(messages.map((item) => item.id)).toEqual([
      "message-1",
      "message-2",
      "message-3",
    ]);
    expect(calls).toEqual(["ack:message-1,message-2", "ack:message-3"]);
    expect(persistence.removePendingAcknowledgements).toHaveBeenCalledTimes(2);
  });

  it("deduplicates websocket data against REST and retries stored ACKs before fetching", async () => {
    const realtimeMessage = message("same-message", 4);
    const persistence = memoryPersistence();
    await persistence.persistRealtimeMessage({
      ...realtimeMessage,
      plaintext: "decrypted realtime message",
      status: "received",
    });
    const transport = {
      sync: vi.fn().mockResolvedValue({
        messages: [realtimeMessage],
        next_cursor: 4,
        has_more: false,
      }),
      acknowledge: vi.fn(async (_id: string, ids: string[]) =>
        successfulAck(ids),
      ),
    };

    const messages = await syncPendingMessages(
      conversationId,
      persistence,
      prepare,
      transport,
    );

    expect(messages).toHaveLength(1);
    expect(transport.acknowledge).toHaveBeenCalledTimes(2);
    expect(transport.acknowledge).toHaveBeenCalledWith(conversationId, [
      "same-message",
    ]);
    expect(transport.sync).toHaveBeenCalledWith(conversationId, 0, 100);
  });

  it("keeps ACKs queued when the server does not confirm every locally stored ID", async () => {
    const persistence = memoryPersistence([message("pending-id", 1)], ["pending-id"]);
    const transport = {
      sync: vi.fn(),
      acknowledge: vi.fn().mockResolvedValue(successfulAck([])),
    };

    await expect(
      syncPendingMessages(conversationId, persistence, prepare, transport),
    ).rejects.toThrow("did not acknowledge every locally stored message");
    expect(persistence.removePendingAcknowledgements).not.toHaveBeenCalled();
    expect(transport.sync).not.toHaveBeenCalled();
  });

  it("does not advance the cursor or ACK when an incoming message cannot be authenticated", async () => {
    const persistence = memoryPersistence();
    const transport = {
      sync: vi.fn().mockResolvedValue({
        messages: [message("invalid-message", 1)],
        next_cursor: 1,
        has_more: false,
      }),
      acknowledge: vi.fn(),
    };
    const rejectMessage = async (): Promise<PersistedMessage> => {
      throw new Error("signature invalid");
    };

    await expect(
      syncPendingMessages(conversationId, persistence, rejectMessage, transport),
    ).rejects.toThrow("not acknowledged");
    expect(transport.acknowledge).not.toHaveBeenCalled();
    expect(persistence.persistSyncPage).not.toHaveBeenCalled();
    expect(persistence.persistRejectedMessage).toHaveBeenCalledWith(
      expect.objectContaining({ id: "invalid-message" }),
      "signature invalid",
    );
    expect((await persistence.getState(conversationId)).cursor).toBe(0);
  });

  it("prepares legacy locally stored pending messages before retrying their ACK", async () => {
    const persistence = memoryPersistence([message("legacy-pending", 1)], ["legacy-pending"]);
    const transport = {
      sync: vi.fn().mockResolvedValue({
        messages: [],
        next_cursor: 0,
        has_more: false,
      }),
      acknowledge: vi.fn(async (_id: string, ids: string[]) => successfulAck(ids)),
    };
    await syncPendingMessages(conversationId, persistence, prepare, transport);
    expect(persistence.persistPreparedMessages).toHaveBeenCalledWith(
      conversationId,
      [expect.objectContaining({ id: "legacy-pending", plaintext: "decrypted:legacy-pending" })],
    );
    expect(transport.acknowledge).toHaveBeenCalledWith(conversationId, ["legacy-pending"]);
  });
});
