import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { LogOut, MessageCircle, Plus, Search } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Avatar } from "../../components/Avatar";
import { submitMessage } from "../../api/messages";
import {
  createConversation,
  getConversation,
  listConversations,
} from "../../api/conversations";
import {
  acknowledgePeerKeyChange,
  createMessagePreparer,
  decodeBase64,
  encryptDirectMessage,
  encodeBase64,
  E2EE_PROTOCOL_VERSION,
  getTrustedConversationContext,
  loadPeerKeyStatus,
} from "../messages/e2ee";
import {
  acknowledgeStoredMessages,
  hydrateStoredMessages,
  syncPendingMessages,
} from "../messages/message-sync";
import {
  messagePersistence,
  type PendingSubmission,
  type PersistedMessage,
} from "../messages/message-store";
import { startRealtimeConnection } from "../messages/realtime";
import type { SyncMessage } from "../../types/messaging";
import type {
  Conversation,
  CreateConversationRequest,
} from "../../types/conversations";
import { useAuth } from "../auth/AuthProvider";
import { ChatPanel } from "../messages/ChatPanel";
import { ConversationList } from "./ConversationList";
import { CreateConversationDialog } from "./CreateConversationDialog";

function findExistingConversation(
  conversations: Conversation[],
  userId: string,
  request: CreateConversationRequest,
): Conversation | undefined {
  const expectedParticipants = new Set([
    userId.toLowerCase(),
    ...request.participant_ids.map((participantID) => participantID.toLowerCase()),
  ]);
  return conversations.find(
    (conversation) =>
      conversation.type === request.type &&
      conversation.participants.length === expectedParticipants.size &&
      conversation.participants.every((participant) =>
        expectedParticipants.has(participant.user_id.toLowerCase()),
      ),
  );
}

export function ConversationPage() {
  const { user, logout, error, deviceNotice } = useAuth();
  const [search, setSearch] = useState("");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [createDialogOpen, setCreateDialogOpen] = useState(false);
  const [realtimeConnected, setRealtimeConnected] = useState(false);
  const [realtimeError, setRealtimeError] = useState<string | null>(null);
  const [syncAttempt, setSyncAttempt] = useState(0);
  const [keyActionError, setKeyActionError] = useState<Error | null>(null);
  const [pendingSendError, setPendingSendError] = useState<string | null>(null);
  const [syncStatus, setSyncStatus] = useState<{
    conversationId: string;
    loading: boolean;
    error: Error | null;
  } | null>(null);
  const queryClient = useQueryClient();
  const realtimeConnectedRef = useRef(false);
  const realtimeMessageHandler = useRef<(message: SyncMessage) => Promise<void>>(
    async () => {},
  );

  const persistRealtimeMessage = useCallback(
    async (message: SyncMessage) => {
      if (!user?.id) {
        throw new Error("The authenticated user is unavailable.");
      }
      const conversation = await getConversation(message.conversation_id);
      const prepareMessage = createMessagePreparer(
        conversation.id,
        user.id,
        conversation.type,
      );
      const prepared = await prepareMessage(message);
      await messagePersistence.persistRealtimeMessage(prepared);
      await acknowledgeStoredMessages(message.conversation_id, messagePersistence);
      const messages = await messagePersistence.listMessages(message.conversation_id);
      queryClient.setQueryData(
        ["messages", user?.id, message.conversation_id],
        messages,
      );
    },
    [queryClient, user?.id],
  );
  useEffect(() => {
    realtimeMessageHandler.current = persistRealtimeMessage;
  }, [persistRealtimeMessage]);

  useEffect(() => {
    setKeyActionError(null);
    setPendingSendError(null);
  }, [selectedId]);

  useEffect(() => {
    if (!user?.id) {
      setRealtimeConnected(false);
      return;
    }

    const stopRealtime = startRealtimeConnection({
      onMessage: (message) => realtimeMessageHandler.current(message),
      onStatus: (connected, statusError) => {
        const becameConnected = connected && !realtimeConnectedRef.current;
        realtimeConnectedRef.current = connected;
        setRealtimeConnected(connected);
        setRealtimeError(statusError ?? null);
        if (statusError && user?.id) {
          void queryClient.invalidateQueries({
            queryKey: ["peer-key-status", user.id],
          });
        }
        if (becameConnected || statusError) {
          setSyncAttempt((attempt) => attempt + 1);
        }
      },
    });
    const handleOnline = () => {
      setSyncAttempt((attempt) => attempt + 1);
    };
    window.addEventListener("online", handleOnline);
    return () => {
      window.removeEventListener("online", handleOnline);
      stopRealtime();
      realtimeConnectedRef.current = false;
      setRealtimeConnected(false);
    };
  }, [queryClient, user?.id]);

  const conversationsQueryKey = ["conversations", user?.id] as const;
  const conversationsQuery = useQuery({
    queryKey: conversationsQueryKey,
    queryFn: listConversations,
    enabled: Boolean(user?.id),
  });
  const conversations = conversationsQuery.data ?? [];
  const selectedFromList = conversations.find(
    (conversation) => conversation.id === selectedId,
  );
  const detailsQuery = useQuery({
    queryKey: [...conversationsQueryKey, "detail", selectedId],
    queryFn: () => {
      if (!selectedId) {
        throw new Error("Select a conversation to view its details.");
      }
      return getConversation(selectedId);
    },
    enabled: Boolean(selectedId && user?.id),
  });
  const selectedConversation = detailsQuery.data ?? selectedFromList;
  const messagePreparer = useMemo(
    () =>
      selectedConversation && user?.id
        ? createMessagePreparer(
            selectedConversation.id,
            user.id,
            selectedConversation.type,
          )
        : null,
    [selectedConversation?.id, selectedConversation?.type, user?.id],
  );
  const peerKeyQuery = useQuery({
    queryKey: ["peer-key-status", user?.id, selectedId],
    queryFn: () => {
      if (!selectedId || !user?.id) {
        throw new Error("Select a direct conversation to inspect device keys.");
      }
      return loadPeerKeyStatus(selectedId, user.id);
    },
    enabled: Boolean(
      selectedConversation?.type === "direct" && selectedId && user?.id,
    ),
    retry: false,
    staleTime: 0,
  });
  const messagesQuery = useQuery({
    queryKey: ["messages", user?.id, selectedId],
    queryFn: async () => {
      if (!selectedId || !selectedConversation) {
        throw new Error("Select a conversation to load messages.");
      }
      if (selectedConversation.type === "group" || !messagePreparer) {
        return [];
      }
      return hydrateStoredMessages(
        selectedId,
        messagePersistence,
        messagePreparer,
      );
    },
    enabled: Boolean(selectedId && user?.id && selectedConversation),
    staleTime: Infinity,
  });
  const pendingSendsQuery = useQuery({
    queryKey: ["pending-sends", user?.id, selectedId],
    queryFn: () => {
      if (!selectedId) {
        throw new Error("Select a conversation to load pending sends.");
      }
      return messagePersistence.listPendingSubmissions(selectedId);
    },
    enabled: Boolean(selectedId && user?.id),
    staleTime: 0,
  });
  useEffect(() => {
    if (!selectedId || !user?.id || !selectedConversation) {
      return;
    }

    if (selectedConversation.type === "group" || !messagePreparer) {
      setSyncStatus({ conversationId: selectedId, loading: false, error: null });
      return;
    }

    let active = true;
    setSyncStatus({ conversationId: selectedId, loading: true, error: null });
    void syncPendingMessages(selectedId, messagePersistence, messagePreparer)
      .then((messages) => {
        if (active) {
          queryClient.setQueryData(
            ["messages", user.id, selectedId],
            messages,
          );
        }
      })
      .catch((syncError: unknown) => {
        if (active) {
          setSyncStatus({
            conversationId: selectedId,
            loading: false,
            error:
              syncError instanceof Error
                ? syncError
                : new Error("Message synchronization failed."),
          });
        }
      })
      .finally(() => {
        if (active) {
          setSyncStatus((current) =>
            current?.conversationId === selectedId
              ? { ...current, loading: false }
              : current,
          );
        }
      });

    return () => {
      active = false;
    };
  }, [
    messagePreparer,
    queryClient,
    selectedConversation?.type,
    selectedId,
    syncAttempt,
    user?.id,
  ]);
  const createMutation = useMutation({
    mutationFn: createConversation,
    onSuccess: async (conversation) => {
      queryClient.setQueryData(
        [...conversationsQueryKey, "detail", conversation.id],
        conversation,
      );
      await queryClient.invalidateQueries({ queryKey: conversationsQueryKey });
      setSelectedId(conversation.id);
    },
  });
  const peerKeyError =
    keyActionError ??
    (peerKeyQuery.error instanceof Error ? peerKeyQuery.error : null);
  const initials = user?.email.slice(0, 2).toUpperCase() ?? "ME";

  async function handleSend(text: string, clientMessageId: string): Promise<boolean> {
    if (!user || !selectedConversation || selectedConversation.type !== "direct") {
      throw new Error("Only direct conversations can send encrypted messages.");
    }
    const context = await getTrustedConversationContext(selectedConversation.id, user.id);
    const existing = await messagePersistence.getPendingSubmission(
      selectedConversation.id,
      clientMessageId,
    );
    let ciphertext: Uint8Array;
    if (existing) {
      if (existing.plaintext !== text) {
        throw new Error("This client message ID is already bound to another encrypted draft. Restore the original text to retry safely.");
      }
      if (
        existing.recipientDeviceId !== context.directory.recipient.device_id ||
        existing.recipientEncryptionFingerprint !==
          context.directory.recipient.encryption_fingerprint
      ) {
        throw new Error("The recipient's keys changed after this message was encrypted. Do not retry it; verify the new keys and compose a new message.");
      }
      ciphertext = decodeBase64(existing.ciphertext);
    } else {
      ciphertext = await encryptDirectMessage(
        context.identity,
        context.directory,
        text,
        clientMessageId,
      );
      await messagePersistence.savePendingSubmission({
        id: `${selectedConversation.id}:${clientMessageId}`,
        conversationId: selectedConversation.id,
        clientMessageId,
        plaintext: text,
        ciphertext: encodeBase64(ciphertext),
        recipientDeviceId: context.directory.recipient.device_id,
        recipientEncryptionFingerprint:
          context.directory.recipient.encryption_fingerprint,
        protocolVersion: E2EE_PROTOCOL_VERSION,
        createdAt: new Date().toISOString(),
      });
    }
    const response = await submitMessage(selectedConversation.id, {
      client_message_id: clientMessageId,
      ciphertext,
      recipient_device_ids: [context.directory.recipient.device_id],
      protocol_version: E2EE_PROTOCOL_VERSION,
    });
    if (
      response.conversation_id !== selectedConversation.id ||
      response.client_message_id !== clientMessageId ||
      !response.id ||
      !Number.isSafeInteger(response.sequence_number) ||
      Number.isNaN(Date.parse(response.created_at))
    ) {
      throw new Error("The API returned an invalid message submission response.");
    }
    const sentMessage: PersistedMessage = {
      id: response.id,
      conversation_id: selectedConversation.id,
      sequence_number: response.sequence_number,
      sender_user_id: user.id,
      sender_device_id: context.identity.deviceId ?? "",
      ciphertext: encodeBase64(ciphertext),
      message_type: "content",
      protocol_version: E2EE_PROTOCOL_VERSION,
      created_at: response.created_at,
      plaintext: text,
      status: "sent",
    };
    await messagePersistence.persistOutgoingMessage(
      selectedConversation.id,
      clientMessageId,
      sentMessage,
    );
    const messageKey = ["messages", user.id, selectedConversation.id] as const;
    const currentMessages = queryClient.getQueryData<PersistedMessage[]>(messageKey) ?? [];
    queryClient.setQueryData(
      messageKey,
      [...currentMessages.filter((message) => message.id !== sentMessage.id), sentMessage].sort(
        (left, right) =>
          left.sequence_number - right.sequence_number || left.id.localeCompare(right.id),
      ),
    );
    await queryClient.invalidateQueries({
      queryKey: ["pending-sends", user.id, selectedConversation.id],
    });
    setPendingSendError(null);
    return true;
  }

  async function retryPendingSend(submission: PendingSubmission): Promise<boolean> {
    try {
      return await handleSend(submission.plaintext, submission.clientMessageId);
    } catch (retryError) {
      setPendingSendError(
        retryError instanceof Error
          ? retryError.message
          : "The encrypted message could not be retried.",
      );
      return false;
    }
  }

  async function trustChangedPeerKey() {
    if (
      !user?.id ||
      !selectedId ||
      peerKeyQuery.data?.state !== "changed"
    ) {
      return;
    }
    setKeyActionError(null);
    try {
      await acknowledgePeerKeyChange(
        selectedId,
        user.id,
        peerKeyQuery.data.directory.recipient.identity_fingerprint,
        peerKeyQuery.data.directory.recipient.encryption_fingerprint,
      );
      await queryClient.invalidateQueries({
        queryKey: ["peer-key-status", user.id, selectedId],
      });
      setSyncAttempt((attempt) => attempt + 1);
    } catch (error) {
      setKeyActionError(
        error instanceof Error ? error : new Error("The new device keys could not be trusted."),
      );
    }
  }

  async function handleCreate(request: CreateConversationRequest) {
    if (!user || !conversationsQuery.data) {
      throw new Error("Load your conversations before creating a new one.");
    }

    const existing = findExistingConversation(
      conversationsQuery.data,
      user.id,
      request,
    );
    if (existing) {
      setSelectedId(existing.id);
      return existing;
    }

    return createMutation.mutateAsync(request);
  }

  return (
    <main className="h-dvh min-h-[520px] bg-[#f2f5f1] p-0 text-slate-800 md:p-4">
      <div className="mx-auto flex h-full w-full max-w-[1600px] overflow-hidden bg-white shadow-xl shadow-slate-900/5 md:rounded-2xl md:border md:border-slate-200/80">
        <aside
          aria-label="Conversations"
          className="flex w-full shrink-0 flex-col border-r border-slate-200/80 bg-white md:w-[350px] xl:w-[390px]"
        >
          <header className="flex h-[76px] items-center justify-between border-b border-slate-100 px-5">
            <a aria-label="notWhatsapp home" className="flex items-center gap-3" href="/">
              <span className="grid size-10 place-items-center rounded-xl bg-emerald-700 text-white shadow-sm shadow-emerald-900/15">
                <MessageCircle aria-hidden="true" size={20} />
              </span>
              <span>
                <span className="block text-[17px] font-semibold tracking-tight text-slate-900">
                  notWhatsapp
                </span>
                <span className="block text-[11px] font-medium tracking-wide text-slate-400">
                  MESSAGES, IN SYNC
                </span>
              </span>
            </a>
            <span className="rounded-full bg-emerald-50 px-2.5 py-1 text-[10px] font-semibold tracking-wide text-emerald-800">
              SIGNED IN
            </span>
          </header>

          <div className="px-5 pt-5 pb-3">
            <div className="flex items-center justify-between gap-3">
              <h1 className="text-xl font-semibold tracking-tight text-slate-900">
                Messages
              </h1>
              <button
                className="inline-flex items-center gap-1.5 rounded-lg bg-emerald-700 px-3 py-2 text-xs font-semibold text-white transition hover:bg-emerald-800 disabled:cursor-not-allowed disabled:opacity-50"
                disabled={!conversationsQuery.data}
                onClick={() => setCreateDialogOpen(true)}
                title={
                  conversationsQuery.data
                    ? "Create a conversation"
                    : "Load conversations before creating one"
                }
                type="button"
              >
                <Plus aria-hidden="true" size={15} />
                New
              </button>
            </div>
            <label className="relative mt-4 block">
              <Search
                aria-hidden="true"
                className="absolute top-1/2 left-3 -translate-y-1/2 text-slate-400"
                size={17}
              />
              <input
                aria-label="Search conversations"
                className="h-11 w-full rounded-xl border border-slate-200 bg-slate-50 pr-4 pl-10 text-sm outline-none transition placeholder:text-slate-400 focus:border-emerald-600/50 focus:bg-white focus:ring-4 focus:ring-emerald-700/5"
                onChange={(event) => setSearch(event.target.value)}
                placeholder="Search conversations"
                type="search"
                value={search}
              />
            </label>
          </div>

          <div className="flex-1 overflow-y-auto px-3 pb-3">
            <p className="px-2 pt-2 pb-2 text-[11px] font-semibold tracking-[0.12em] text-slate-400 uppercase">
              Recent
            </p>
            <ConversationList
              conversations={conversations}
              error={conversationsQuery.error}
              isLoading={conversationsQuery.isLoading}
              onRetry={() => void conversationsQuery.refetch()}
              onSelect={setSelectedId}
              search={search}
              selectedId={selectedId}
            />
          </div>

          <footer className="border-t border-slate-100 p-4">
            {deviceNotice && (
              <p className="mb-3 rounded-lg bg-amber-50 px-3 py-2 text-xs leading-relaxed text-amber-900" role="status">
                {deviceNotice}
              </p>
            )}
            {error && (
              <p className="mb-3 rounded-lg bg-red-50 px-3 py-2 text-xs text-red-700" role="alert">
                {error}
              </p>
            )}
            <div className="flex items-center gap-3 rounded-xl bg-slate-50 p-3">
              <Avatar color="#dce8df" initials={initials} size="medium" />
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm font-semibold text-slate-800">
                  {user?.email ?? "Signed in"}
                </span>
                <span className="mt-0.5 block text-xs text-slate-500">
                  Authenticated account
                </span>
              </span>
              <button
                aria-label="Sign out"
                className="grid size-9 shrink-0 place-items-center rounded-lg text-slate-500 transition hover:bg-white hover:text-slate-800"
                onClick={() => void logout()}
                title="Sign out"
                type="button"
              >
                <LogOut aria-hidden="true" size={17} />
              </button>
            </div>
          </footer>
        </aside>

        <section
          aria-label={
            selectedConversation
              ? "Selected conversation"
              : "No conversation selected"
          }
          className={`min-w-0 flex-1 ${
            selectedConversation ? "flex" : "hidden md:flex"
          }`}
        >
          {selectedConversation && user ? (
            <ChatPanel
              conversation={selectedConversation}
              currentUserId={user.id}
              error={
                syncStatus?.conversationId === selectedId
                  ? syncStatus.error ?? (messagesQuery.error instanceof Error ? messagesQuery.error : null)
                  : messagesQuery.error
              }
              isLoading={
                messagesQuery.isLoading ||
                (syncStatus?.conversationId === selectedId &&
                  syncStatus.loading &&
                  !messagesQuery.data?.length)
              }
              messages={messagesQuery.data ?? []}
              pendingSubmissions={pendingSendsQuery.data ?? []}
              onBack={() => setSelectedId(null)}
              onRetry={() => setSyncAttempt((attempt) => attempt + 1)}
              onRetryPending={retryPendingSend}
              onSend={handleSend}
              onTrustPeerKey={() => void trustChangedPeerKey()}
              peerKeyError={peerKeyError}
              peerKeyStatus={peerKeyQuery.data ?? null}
              isLoadingPeerKeys={
                selectedConversation.type === "direct" &&
                peerKeyQuery.isLoading
              }
              pendingSendError={pendingSendError}
              realtimeConnected={realtimeConnected}
              realtimeError={realtimeError}
            />
          ) : (
            <div className="relative flex flex-1 flex-col items-center justify-center overflow-hidden bg-[#f8faf8] px-8 text-center">
              <div className="pointer-events-none absolute inset-0 opacity-40 [background-image:radial-gradient(#d7e3da_0.7px,transparent_0.7px)] [background-size:20px_20px]" />
              <div className="relative">
                <span className="mx-auto grid size-20 place-items-center rounded-[28px] bg-white text-emerald-700 shadow-lg shadow-slate-900/5 ring-1 ring-slate-200/70">
                  <MessageCircle aria-hidden="true" size={34} strokeWidth={1.6} />
                </span>
                <h2 className="mt-7 text-2xl font-semibold tracking-tight text-slate-800">
                  {conversations.length === 0
                    ? "Start a conversation"
                    : "Select a conversation"}
                </h2>
                <p className="mx-auto mt-2 max-w-sm text-sm leading-6 text-slate-500">
                  {conversations.length === 0
                    ? "Create a direct or group conversation to get started."
                    : "Choose a conversation from the list to view its participants."}
                </p>
                {conversations.length === 0 && (
                  <button
                    className="mt-5 inline-flex items-center gap-2 rounded-lg bg-emerald-700 px-4 py-2.5 text-sm font-semibold text-white hover:bg-emerald-800 disabled:cursor-not-allowed disabled:opacity-50"
                    disabled={!conversationsQuery.data}
                    onClick={() => setCreateDialogOpen(true)}
                    type="button"
                  >
                    <Plus aria-hidden="true" size={16} />
                    New conversation
                  </button>
                )}
              </div>
            </div>
          )}
        </section>
      </div>
      {createDialogOpen && user && (
        <CreateConversationDialog
          isCreating={createMutation.isPending}
          onClose={() => setCreateDialogOpen(false)}
          onCreate={handleCreate}
          userId={user.id}
        />
      )}
    </main>
  );
}
