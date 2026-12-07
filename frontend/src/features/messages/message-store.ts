import type { SyncMessage, SyncPage } from "../../types/messaging";

export interface ConversationSyncState {
  conversationId: string;
  cursor: number;
  pendingAcknowledgementIds: string[];
}

export interface PersistedMessage extends SyncMessage {
  plaintext?: string;
  status?: "received" | "sent";
  displayError?: string;
}

export interface PendingSubmission {
  id: string;
  conversationId: string;
  clientMessageId: string;
  plaintext: string;
  ciphertext: string;
  recipientDeviceId: string;
  recipientEncryptionFingerprint: string;
  protocolVersion: number;
  createdAt: string;
}

export interface MessagePersistence {
  getState(conversationId: string): Promise<ConversationSyncState>;
  listMessages(conversationId: string): Promise<PersistedMessage[]>;
  persistSyncPage(
    conversationId: string,
    page: SyncPage,
    messages: PersistedMessage[],
  ): Promise<void>;
  persistRealtimeMessage(message: PersistedMessage): Promise<void>;
  persistPreparedMessages(
    conversationId: string,
    messages: PersistedMessage[],
  ): Promise<void>;
  persistRejectedMessage(message: SyncMessage, displayError: string): Promise<void>;
  getPendingSubmission(
    conversationId: string,
    clientMessageId: string,
  ): Promise<PendingSubmission | undefined>;
  listPendingSubmissions(conversationId: string): Promise<PendingSubmission[]>;
  savePendingSubmission(submission: PendingSubmission): Promise<void>;
  persistOutgoingMessage(
    conversationId: string,
    clientMessageId: string,
    message: PersistedMessage,
  ): Promise<void>;
  removePendingAcknowledgements(conversationId: string, messageIds: string[]): Promise<void>;
}

const databaseName = "relay-messages";
const databaseVersion = 2;
const messagesStoreName = "messages";
const stateStoreName = "conversation-state";
const submissionsStoreName = "outgoing-submissions";

interface StoredMessage extends PersistedMessage {
  key: string;
}

interface StoredSubmission extends PendingSubmission {
  key: string;
}

function openDatabase(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    if (typeof indexedDB === "undefined") {
      reject(new Error("Durable browser message storage is unavailable."));
      return;
    }

    const request = indexedDB.open(databaseName, databaseVersion);
    request.onupgradeneeded = () => {
      const database = request.result;
      if (!database.objectStoreNames.contains(messagesStoreName)) {
        const messages = database.createObjectStore(messagesStoreName, { keyPath: "key" });
        messages.createIndex("conversation_id", "conversation_id", { unique: false });
      } else {
        const messages = request.transaction?.objectStore(messagesStoreName);
        if (messages && !messages.indexNames.contains("conversation_id")) {
          messages.createIndex("conversation_id", "conversation_id", { unique: false });
        }
      }
      if (!database.objectStoreNames.contains(stateStoreName)) {
        database.createObjectStore(stateStoreName, { keyPath: "conversationId" });
      }
      if (!database.objectStoreNames.contains(submissionsStoreName)) {
        const submissions = database.createObjectStore(submissionsStoreName, { keyPath: "key" });
        submissions.createIndex("conversation_id", "conversationId", { unique: false });
      }
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(new Error("Could not open durable message storage."));
    request.onblocked = () => reject(new Error("Durable message storage is blocked."));
  });
}

function messageKey(conversationId: string, messageId: string): string {
  return `${conversationId}:${messageId}`;
}

function emptyState(conversationId: string): ConversationSyncState {
  return { conversationId, cursor: 0, pendingAcknowledgementIds: [] };
}

function transactionResult(
  database: IDBDatabase,
  stores: string[],
  mode: IDBTransactionMode,
  operation: (transaction: IDBTransaction) => void,
): Promise<void> {
  return new Promise((resolve, reject) => {
    const transaction = database.transaction(stores, mode);
    try {
      operation(transaction);
    } catch (error) {
      database.close();
      reject(error);
      return;
    }
    transaction.oncomplete = () => {
      database.close();
      resolve();
    };
    transaction.onerror = () => {
      database.close();
      reject(new Error("Could not update durable message storage."));
    };
    transaction.onabort = () => {
      database.close();
      reject(new Error("Could not update durable message storage."));
    };
  });
}

export const messagePersistence: MessagePersistence = {
  async getState(conversationId) {
    const database = await openDatabase();
    return new Promise((resolve, reject) => {
      const transaction = database.transaction(stateStoreName, "readonly");
      const request = transaction.objectStore(stateStoreName).get(conversationId);
      request.onsuccess = () =>
        resolve((request.result as ConversationSyncState | undefined) ?? emptyState(conversationId));
      request.onerror = () => reject(new Error("Could not read message synchronization state."));
      transaction.oncomplete = () => database.close();
      transaction.onerror = () => reject(new Error("Could not read message synchronization state."));
      transaction.onabort = () => reject(new Error("Could not read message synchronization state."));
    });
  },

  async listMessages(conversationId) {
    const database = await openDatabase();
    return new Promise((resolve, reject) => {
      const transaction = database.transaction(messagesStoreName, "readonly");
      const request = transaction
        .objectStore(messagesStoreName)
        .index("conversation_id")
        .getAll(conversationId);
      request.onsuccess = () => {
        const messages = (request.result as StoredMessage[])
          .sort(
            (left, right) =>
              left.sequence_number - right.sequence_number || left.id.localeCompare(right.id),
          )
          .map(({ key: _key, ...message }) => message);
        resolve(messages);
      };
      request.onerror = () => reject(new Error("Could not read stored messages."));
      transaction.oncomplete = () => database.close();
      transaction.onerror = () => reject(new Error("Could not read stored messages."));
      transaction.onabort = () => reject(new Error("Could not read stored messages."));
    });
  },

  async persistSyncPage(conversationId, page, preparedMessages) {
    if (
      preparedMessages.length !== page.messages.length ||
      preparedMessages.some(
        (message, index) =>
          message.id !== page.messages[index].id ||
          message.conversation_id !== conversationId ||
          message.plaintext === undefined ||
          message.displayError !== undefined,
      )
    ) {
      throw new Error("Cannot persist or acknowledge unverified incoming messages.");
    }
    const database = await openDatabase();
    await transactionResult(
      database,
      [messagesStoreName, stateStoreName],
      "readwrite",
      (transaction) => {
        const messages = transaction.objectStore(messagesStoreName);
        for (const message of preparedMessages) {
          messages.put({
            ...message,
            key: messageKey(conversationId, message.id),
          } satisfies StoredMessage);
        }
        const states = transaction.objectStore(stateStoreName);
        const request = states.get(conversationId);
        request.onsuccess = () => {
          const current =
            (request.result as ConversationSyncState | undefined) ?? emptyState(conversationId);
          const pending = new Set(current.pendingAcknowledgementIds);
          preparedMessages.forEach((message) => pending.add(message.id));
          states.put({
            conversationId,
            cursor: Math.max(current.cursor, page.next_cursor),
            pendingAcknowledgementIds: [...pending],
          } satisfies ConversationSyncState);
        };
      },
    );
  },

  async persistRealtimeMessage(message) {
    if (message.plaintext === undefined || message.displayError !== undefined) {
      throw new Error("Cannot persist or acknowledge an unverified realtime message.");
    }
    const database = await openDatabase();
    await transactionResult(
      database,
      [messagesStoreName, stateStoreName],
      "readwrite",
      (transaction) => {
        const messages = transaction.objectStore(messagesStoreName);
        const key = messageKey(message.conversation_id, message.id);
        const request = messages.get(key);
        request.onsuccess = () => {
          messages.put({
            ...request.result,
            ...message,
            key,
            displayError: undefined,
          } satisfies StoredMessage);
          const states = transaction.objectStore(stateStoreName);
          const stateRequest = states.get(message.conversation_id);
          stateRequest.onsuccess = () => {
            const current =
              (stateRequest.result as ConversationSyncState | undefined) ??
              emptyState(message.conversation_id);
            states.put({
              ...current,
              pendingAcknowledgementIds: [
                ...new Set([...current.pendingAcknowledgementIds, message.id]),
              ],
            } satisfies ConversationSyncState);
          };
        };
      },
    );
  },

  async persistPreparedMessages(conversationId, preparedMessages) {
    for (const message of preparedMessages) {
      if (
        message.conversation_id !== conversationId ||
        message.plaintext === undefined ||
        message.displayError !== undefined
      ) {
        throw new Error("Cannot persist unverified message content.");
      }
    }
    const database = await openDatabase();
    await transactionResult(database, [messagesStoreName], "readwrite", (transaction) => {
      const messages = transaction.objectStore(messagesStoreName);
      for (const message of preparedMessages) {
        messages.put({
          ...message,
          key: messageKey(conversationId, message.id),
        } satisfies StoredMessage);
      }
    });
  },

  async persistRejectedMessage(message, displayError) {
    const database = await openDatabase();
    await transactionResult(database, [messagesStoreName], "readwrite", (transaction) => {
      const messages = transaction.objectStore(messagesStoreName);
      const key = messageKey(message.conversation_id, message.id);
      const request = messages.get(key);
      request.onsuccess = () => {
        messages.put({
          ...request.result,
          ...message,
          key,
          displayError,
        } satisfies StoredMessage);
      };
    });
  },

  async getPendingSubmission(conversationId, clientMessageId) {
    const database = await openDatabase();
    return new Promise((resolve, reject) => {
      const transaction = database.transaction(submissionsStoreName, "readonly");
      const request = transaction
        .objectStore(submissionsStoreName)
        .get(messageKey(conversationId, clientMessageId));
      request.onsuccess = () => {
        const value = request.result as StoredSubmission | undefined;
        if (!value) {
          resolve(undefined);
        } else {
          const { key: _key, ...submission } = value;
          resolve(submission);
        }
      };
      request.onerror = () => reject(new Error("Could not read the encrypted send queue."));
      transaction.oncomplete = () => database.close();
      transaction.onerror = () => reject(new Error("Could not read the encrypted send queue."));
      transaction.onabort = () => reject(new Error("Could not read the encrypted send queue."));
    });
  },

  async listPendingSubmissions(conversationId) {
    const database = await openDatabase();
    return new Promise((resolve, reject) => {
      const transaction = database.transaction(submissionsStoreName, "readonly");
      const request = transaction
        .objectStore(submissionsStoreName)
        .index("conversation_id")
        .getAll(conversationId);
      request.onsuccess = () => {
        resolve(
          (request.result as StoredSubmission[]).map(({ key: _key, ...submission }) => submission),
        );
      };
      request.onerror = () => reject(new Error("Could not read the encrypted send queue."));
      transaction.oncomplete = () => database.close();
      transaction.onerror = () => reject(new Error("Could not read the encrypted send queue."));
      transaction.onabort = () => reject(new Error("Could not read the encrypted send queue."));
    });
  },

  async savePendingSubmission(submission) {
    const database = await openDatabase();
    await transactionResult(database, [submissionsStoreName], "readwrite", (transaction) => {
      const key = messageKey(submission.conversationId, submission.clientMessageId);
      transaction.objectStore(submissionsStoreName).put({
        ...submission,
        id: key,
        key,
      } satisfies StoredSubmission);
    });
  },

  async persistOutgoingMessage(conversationId, clientMessageId, message) {
    if (
      message.conversation_id !== conversationId ||
      message.plaintext === undefined ||
      message.status !== "sent"
    ) {
      throw new Error("Cannot persist an unconfirmed outgoing message.");
    }
    const database = await openDatabase();
    await transactionResult(
      database,
      [messagesStoreName, submissionsStoreName],
      "readwrite",
      (transaction) => {
        transaction.objectStore(messagesStoreName).put({
          ...message,
          key: messageKey(conversationId, message.id),
        } satisfies StoredMessage);
        transaction
          .objectStore(submissionsStoreName)
          .delete(messageKey(conversationId, clientMessageId));
      },
    );
  },

  async removePendingAcknowledgements(conversationId, messageIds) {
    const database = await openDatabase();
    await transactionResult(database, [stateStoreName], "readwrite", (transaction) => {
      const states = transaction.objectStore(stateStoreName);
      const request = states.get(conversationId);
      request.onsuccess = () => {
        const current =
          (request.result as ConversationSyncState | undefined) ?? emptyState(conversationId);
        const removed = new Set(messageIds);
        states.put({
          ...current,
          pendingAcknowledgementIds: current.pendingAcknowledgementIds.filter(
            (messageId) => !removed.has(messageId),
          ),
        } satisfies ConversationSyncState);
      };
    });
  },
};
