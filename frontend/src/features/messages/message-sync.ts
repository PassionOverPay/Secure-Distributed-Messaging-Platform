import {
  acknowledgeMessages,
  MESSAGE_SYNC_PAGE_SIZE,
  syncMessages,
} from "../../api/messages";
import type { AcknowledgementResult, SyncMessage, SyncPage } from "../../types/messaging";
import type { MessagePersistence, PersistedMessage } from "./message-store";

export interface MessageSyncTransport {
  sync(
    conversationId: string,
    afterSequence: number,
    limit: number,
  ): Promise<SyncPage>;
  acknowledge(
    conversationId: string,
    messageIds: string[],
  ): Promise<AcknowledgementResult>;
}

export type MessagePreparer = (message: SyncMessage) => Promise<PersistedMessage>;

const apiTransport: MessageSyncTransport = {
  sync: syncMessages,
  acknowledge: acknowledgeMessages,
};
const activeSynchronizations = new Map<string, Promise<SyncMessage[]>>();

export async function acknowledgeStoredMessages(
  conversationId: string,
  persistence: MessagePersistence,
  transport: MessageSyncTransport = apiTransport,
): Promise<void> {
  while (true) {
    const state = await persistence.getState(conversationId);
    const batch = state.pendingAcknowledgementIds.slice(0, MESSAGE_SYNC_PAGE_SIZE);
    if (batch.length === 0) {
      return;
    }
    const storedMessages = await persistence.listMessages(conversationId);
    const storedIds = new Set(
      storedMessages
        .filter((message) => message.plaintext !== undefined && message.displayError === undefined)
        .map((message) => message.id),
    );
    if (batch.some((messageId) => !storedIds.has(messageId))) {
      throw new Error("Only authenticated messages durably stored in this browser can be acknowledged.");
    }
    const result = await transport.acknowledge(conversationId, batch);
    const acknowledged = new Set(result.acknowledged_message_ids);
    if (batch.some((messageId) => !acknowledged.has(messageId))) {
      throw new Error("The server did not acknowledge every locally stored message.");
    }
    await persistence.removePendingAcknowledgements(conversationId, batch);
  }
}

async function preparePendingAcknowledgements(
  conversationId: string,
  persistence: MessagePersistence,
  prepareMessage: MessagePreparer,
): Promise<void> {
  const state = await persistence.getState(conversationId);
  if (state.pendingAcknowledgementIds.length === 0) {
    return;
  }
  const messages = await persistence.listMessages(conversationId);
  const byId = new Map(messages.map((message) => [message.id, message]));
  const prepared: PersistedMessage[] = [];
  for (const messageId of state.pendingAcknowledgementIds) {
    const message = byId.get(messageId);
    if (!message) {
      throw new Error("A locally queued message acknowledgement has no durable message record.");
    }
    if (message.plaintext !== undefined && message.displayError === undefined) {
      continue;
    }
    try {
      prepared.push(await prepareMessage(message));
    } catch (error) {
      const reason =
        error instanceof Error ? error.message : "The incoming message could not be verified.";
      await persistence.persistRejectedMessage(message, reason);
      throw new Error(`A pending message could not be authenticated or decrypted and was not acknowledged. ${reason}`);
    }
  }
  if (prepared.length > 0) {
    await persistence.persistPreparedMessages(conversationId, prepared);
  }
}

function validatePage(
  conversationId: string,
  page: SyncPage,
  afterSequence: number,
): void {
  if (
    !Array.isArray(page.messages) ||
    !Number.isSafeInteger(page.next_cursor) ||
    page.next_cursor < afterSequence ||
    typeof page.has_more !== "boolean"
  ) {
    throw new Error("The API returned an invalid message synchronization page.");
  }
  if (page.has_more && (page.messages.length === 0 || page.next_cursor <= afterSequence)) {
    throw new Error("Message synchronization did not advance its pagination cursor.");
  }
  let previousSequence = afterSequence;
  for (const message of page.messages) {
    if (
      !isSyncMessage(message) ||
      message.conversation_id !== conversationId ||
      message.sequence_number <= previousSequence
    ) {
      throw new Error("The API returned an invalid or unordered message.");
    }
    previousSequence = message.sequence_number;
  }
  if (
    (page.messages.length > 0 &&
      page.next_cursor !== page.messages[page.messages.length - 1].sequence_number) ||
    (page.messages.length === 0 && page.next_cursor !== afterSequence)
  ) {
    throw new Error("The API returned an inconsistent message synchronization cursor.");
  }
}

async function performSynchronization(
  conversationId: string,
  persistence: MessagePersistence,
  prepareMessage: MessagePreparer,
  transport: MessageSyncTransport = apiTransport,
): Promise<SyncMessage[]> {
  await preparePendingAcknowledgements(conversationId, persistence, prepareMessage);
  await acknowledgeStoredMessages(conversationId, persistence, transport);
  let cursor = (await persistence.getState(conversationId)).cursor;
  let hasMore = true;

  while (hasMore) {
    const page = await transport.sync(conversationId, cursor, MESSAGE_SYNC_PAGE_SIZE);
    validatePage(conversationId, page, cursor);
    const preparedMessages: PersistedMessage[] = [];
    for (const message of page.messages) {
      try {
        preparedMessages.push(await prepareMessage(message));
      } catch (error) {
        const reason =
          error instanceof Error ? error.message : "The incoming message could not be verified.";
        await persistence.persistRejectedMessage(message, reason);
        throw new Error(`A message could not be authenticated or decrypted and was not acknowledged. ${reason}`);
      }
    }
    await persistence.persistSyncPage(conversationId, page, preparedMessages);
    cursor = page.next_cursor;
    await acknowledgeStoredMessages(conversationId, persistence, transport);
    hasMore = page.has_more;
  }

  return persistence.listMessages(conversationId);
}

export function syncPendingMessages(
  conversationId: string,
  persistence: MessagePersistence,
  prepareMessage: MessagePreparer,
  transport: MessageSyncTransport = apiTransport,
): Promise<SyncMessage[]> {
  const active = activeSynchronizations.get(conversationId);
  if (active) {
    return active;
  }
  const synchronization = performSynchronization(
    conversationId,
    persistence,
    prepareMessage,
    transport,
  ).finally(() => {
    if (activeSynchronizations.get(conversationId) === synchronization) {
      activeSynchronizations.delete(conversationId);
    }
  });
  activeSynchronizations.set(conversationId, synchronization);
  return synchronization;
}

export async function hydrateStoredMessages(
  conversationId: string,
  persistence: MessagePersistence,
  prepareMessage: MessagePreparer,
): Promise<SyncMessage[]> {
  const messages = await persistence.listMessages(conversationId);
  const prepared: PersistedMessage[] = [];
  for (const message of messages) {
    if (message.plaintext !== undefined && message.displayError === undefined) {
      continue;
    }
    try {
      prepared.push(await prepareMessage(message));
    } catch (error) {
      const reason =
        error instanceof Error ? error.message : "The incoming message could not be verified.";
      await persistence.persistRejectedMessage(message, reason);
    }
  }
  if (prepared.length > 0) {
    await persistence.persistPreparedMessages(conversationId, prepared);
  }
  return persistence.listMessages(conversationId);
}

export function isSyncMessage(value: unknown): value is SyncMessage {
  if (!value || typeof value !== "object") {
    return false;
  }
  const message = value as Partial<SyncMessage>;
  return (
    typeof message.id === "string" &&
    typeof message.conversation_id === "string" &&
    Number.isSafeInteger(message.sequence_number) &&
    typeof message.sender_user_id === "string" &&
    typeof message.sender_device_id === "string" &&
    typeof message.ciphertext === "string" &&
    (message.message_type === "content" ||
      message.message_type === "sender_key_distribution") &&
    Number.isInteger(message.protocol_version) &&
    typeof message.created_at === "string" &&
    !Number.isNaN(Date.parse(message.created_at))
  );
}
