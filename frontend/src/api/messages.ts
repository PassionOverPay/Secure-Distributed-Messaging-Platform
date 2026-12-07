import { apiRequest } from "./client";
import type {
  AcknowledgementResult,
  MessageSubmissionInput,
  MessageSubmissionResponse,
  SyncPage,
} from "../types/messaging";

export const MESSAGE_SYNC_PAGE_SIZE = 100;

export function createClientMessageId(): string {
  return crypto.randomUUID();
}

function encodeBytesAsBase64(bytes: Uint8Array): string {
  let binary = "";
  const chunkSize = 0x8000;
  for (let offset = 0; offset < bytes.length; offset += chunkSize) {
    binary += String.fromCharCode(...bytes.subarray(offset, offset + chunkSize));
  }
  return btoa(binary);
}

export function submitMessage(
  conversationId: string,
  input: MessageSubmissionInput,
): Promise<MessageSubmissionResponse> {
  return apiRequest<MessageSubmissionResponse>(
    `/conversations/${encodeURIComponent(conversationId)}/messages`,
    {
      method: "POST",
      body: {
        client_message_id: input.client_message_id,
        message_type: "content",
        ciphertext: encodeBytesAsBase64(input.ciphertext),
        sender_key_id: null,
        group_epoch: null,
        recipient_device_id: null,
        recipient_device_ids: input.recipient_device_ids,
        protocol_version: input.protocol_version,
      },
      authenticated: true,
    },
  );
}

export function syncMessages(
  conversationId: string,
  afterSequence: number,
  limit = MESSAGE_SYNC_PAGE_SIZE,
): Promise<SyncPage> {
  const query = new URLSearchParams({
    after_seq: String(afterSequence),
    limit: String(limit),
  });
  return apiRequest<SyncPage>(
    `/conversations/${encodeURIComponent(conversationId)}/messages/sync?${query}`,
    { authenticated: true },
  );
}

export function acknowledgeMessages(
  conversationId: string,
  messageIds: string[],
): Promise<AcknowledgementResult> {
  return apiRequest<AcknowledgementResult>(
    `/conversations/${encodeURIComponent(conversationId)}/messages/ack`,
    {
      method: "POST",
      body: { message_ids: messageIds },
      authenticated: true,
    },
  );
}

export function createWebSocketTicket(): Promise<{ ticket: string; expires_at: string }> {
  return apiRequest("/auth/ws-ticket", {
    method: "POST",
    authenticated: true,
  });
}
