import { ArrowLeft, LoaderCircle, RotateCw } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Avatar } from "../../components/Avatar";
import type { PeerKeyStatus } from "./e2ee";
import type { PendingSubmission, PersistedMessage } from "./message-store";
import type { Conversation } from "../../types/conversations";
import { MessageComposer } from "./MessageComposer";

interface ChatPanelProps {
  conversation: Conversation;
  currentUserId: string;
  messages: PersistedMessage[];
  pendingSubmissions: PendingSubmission[];
  isLoading: boolean;
  error: Error | null;
  peerKeyStatus: PeerKeyStatus | null;
  isLoadingPeerKeys: boolean;
  peerKeyError: Error | null;
  pendingSendError: string | null;
  realtimeConnected: boolean;
  realtimeError: string | null;
  onBack: () => void;
  onRetry: () => void;
  onTrustPeerKey: () => void;
  onRetryPending: (submission: PendingSubmission) => Promise<boolean>;
  onSend: (text: string, clientMessageId: string) => Promise<boolean>;
}

function formatTime(value: string): string {
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? "Unknown time"
    : date.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

function MessageBubble({
  message,
  currentUserId,
}: {
  message: PersistedMessage;
  currentUserId: string;
}) {
  const isOutgoing =
    message.sender_user_id.toLowerCase() === currentUserId.toLowerCase();
  return (
    <div className={`flex ${isOutgoing ? "justify-end" : "justify-start"}`}>
      <div
        className={`max-w-[min(82%,42rem)] rounded-2xl px-4 py-2.5 shadow-sm ${
          isOutgoing
            ? "rounded-br-md bg-[#dff4e7] text-slate-800"
            : "rounded-bl-md border border-slate-100 bg-white text-slate-700"
        }`}
      >
        {message.plaintext !== undefined ? (
          <p className="text-[13.5px] leading-[1.65] break-words whitespace-pre-wrap">
            {message.plaintext}
          </p>
        ) : (
          <p className="text-[13px] leading-[1.65] text-red-700" role="alert">
            {message.displayError ?? "This message could not be authenticated or decrypted."}
          </p>
        )}
        {message.displayError && message.plaintext !== undefined && (
          <p className="mt-1 text-[11px] text-amber-800" role="status">
            The sender's current device keys changed after this message was verified.
          </p>
        )}
        <div className="mt-1 flex items-center justify-end gap-1.5">
          <span className="text-[10px] text-slate-400">
            {isOutgoing ? "Sent to server" : "Participant"} · seq {message.sequence_number}
          </span>
          <time className="text-[10px] text-slate-400" dateTime={message.created_at}>
            {formatTime(message.created_at)}
          </time>
        </div>
      </div>
    </div>
  );
}

export function ChatPanel({
  conversation,
  currentUserId,
  messages,
  pendingSubmissions,
  isLoading,
  error,
  peerKeyStatus,
  isLoadingPeerKeys,
  peerKeyError,
  pendingSendError,
  realtimeConnected,
  realtimeError,
  onBack,
  onRetry,
  onTrustPeerKey,
  onRetryPending,
  onSend,
}: ChatPanelProps) {
  const messageListRef = useRef<HTMLDivElement>(null);
  const shouldFollowLatest = useRef(true);
  const [showLatest, setShowLatest] = useState(false);
  const [retryingSubmissionId, setRetryingSubmissionId] = useState<string | null>(null);

  useEffect(() => {
    const list = messageListRef.current;
    if (list && shouldFollowLatest.current) {
      list.scrollTop = list.scrollHeight;
      setShowLatest(false);
    } else if (messages.length > 0) {
      setShowLatest(true);
    }
  }, [messages]);

  function trackScroll() {
    const list = messageListRef.current;
    if (!list) {
      return;
    }
    shouldFollowLatest.current =
      list.scrollHeight - list.scrollTop - list.clientHeight < 80;
    if (shouldFollowLatest.current) {
      setShowLatest(false);
    }
  }

  async function retrySubmission(submission: PendingSubmission) {
    setRetryingSubmissionId(submission.clientMessageId);
    try {
      await onRetryPending(submission);
    } finally {
      setRetryingSubmissionId(null);
    }
  }

  const sendBlockedReason =
    conversation.type === "group"
      ? "Group encryption is not implemented. Group messages cannot be sent or acknowledged."
      : peerKeyError
        ? peerKeyError.message
        : isLoadingPeerKeys || !peerKeyStatus
          ? "Checking the recipient's device keys..."
          : peerKeyStatus.state === "changed"
            ? "Sending and receiving are paused until you explicitly verify the changed device keys."
            : undefined;
  const canRetryPending =
    conversation.type === "direct" &&
    !peerKeyError &&
    peerKeyStatus?.state !== "changed" &&
    !isLoadingPeerKeys;

  return (
    <div className="flex min-w-0 flex-1 flex-col bg-[#f7f9f7]">
      <header className="z-10 flex h-[76px] shrink-0 items-center justify-between border-b border-slate-200/80 bg-white px-3 sm:px-5">
        <div className="flex min-w-0 items-center gap-3">
          <button
            aria-label="Back to conversations"
            className="grid size-9 shrink-0 place-items-center rounded-full text-slate-500 hover:bg-slate-100 md:hidden"
            onClick={onBack}
            type="button"
          >
            <ArrowLeft aria-hidden="true" size={19} />
          </button>
          <Avatar
            color={conversation.type === "group" ? "#d8e6d9" : "#dce8df"}
            initials={conversation.type === "group" ? "GR" : "DM"}
            size="medium"
          />
          <div className="min-w-0">
            <h1 className="truncate text-sm font-semibold text-slate-900">
              {conversation.type === "group" ? "Group conversation" : "Direct conversation"}
            </h1>
            <p className="mt-0.5 text-xs text-slate-500">
              {conversation.participants.length} participants
            </p>
          </div>
        </div>
        <span
          aria-label={realtimeConnected ? "Realtime connected" : "Realtime disconnected"}
          className="hidden items-center gap-2 rounded-full bg-slate-50 px-3 py-1.5 text-[11px] font-medium text-slate-500 sm:inline-flex"
        >
          <span className={`size-1.5 rounded-full ${realtimeConnected ? "bg-emerald-500" : "bg-amber-400"}`} />
          {realtimeConnected ? "Connected" : "Reconnecting"}
        </span>
      </header>
      {realtimeError && (
        <p className="border-b border-amber-200 bg-amber-50 px-4 py-2 text-center text-xs text-amber-800" role="status">
          {realtimeError}
        </p>
      )}
      {conversation.type === "direct" && (
        <section className="border-b border-slate-200/80 bg-white px-4 py-3" aria-label="Device key status">
          <p className="text-[11px] font-semibold tracking-wide text-slate-700 uppercase">
            Direct-message encryption · prototype
          </p>
          <p className="mt-1 text-[11px] leading-5 text-slate-500">
            Static device keys are used; this prototype does not provide forward secrecy. Browser storage remains accessible to this browser profile and same-origin scripts.
          </p>
          {isLoadingPeerKeys && (
            <p className="mt-2 text-xs text-slate-500" role="status">Checking device keys...</p>
          )}
          {peerKeyError && (
            <p className="mt-2 text-xs text-red-700" role="alert">{peerKeyError.message}</p>
          )}
          {peerKeyStatus?.state === "first-contact" && (
            <p className="mt-2 text-xs leading-5 text-amber-800" role="note">
              First contact on this browser. Compare these fingerprints with the recipient through a separate trusted channel; TOFU cannot detect a malicious key directory on first use.
            </p>
          )}
          {peerKeyStatus?.state === "trusted" && (
            <p className="mt-2 text-xs text-emerald-800" role="status">
              Keys match the first-use pins stored in this browser (TOFU; not independently verified).
            </p>
          )}
          {peerKeyStatus && (
            <dl className="mt-2 grid gap-1 text-[10px] text-slate-600 sm:grid-cols-2">
              <div>
                <dt className="font-semibold">Identity fingerprint</dt>
                <dd className="break-all font-mono">{peerKeyStatus.directory.recipient.identity_fingerprint}</dd>
              </div>
              <div>
                <dt className="font-semibold">Encryption-key fingerprint</dt>
                <dd className="break-all font-mono">{peerKeyStatus.directory.recipient.encryption_fingerprint}</dd>
              </div>
            </dl>
          )}
          {peerKeyStatus?.state === "changed" && (
            <div className="mt-2 rounded-lg border border-red-200 bg-red-50 p-3">
              <p className="text-xs font-semibold text-red-800" role="alert">
                The recipient's device keys changed. Messages stay paused until you verify the new fingerprints out of band.
              </p>
              {peerKeyStatus.previousTrust && (
                <dl className="mt-2 grid gap-1 text-[10px] text-red-800 sm:grid-cols-2">
                  <div>
                    <dt className="font-semibold">Previously pinned identity key</dt>
                    <dd className="break-all font-mono">{peerKeyStatus.previousTrust.identityFingerprint}</dd>
                  </div>
                  <div>
                    <dt className="font-semibold">Previously pinned encryption key</dt>
                    <dd className="break-all font-mono">{peerKeyStatus.previousTrust.encryptionFingerprint}</dd>
                  </div>
                </dl>
              )}
              <button
                className="mt-3 rounded-lg bg-red-800 px-3 py-2 text-xs font-semibold text-white hover:bg-red-900"
                onClick={onTrustPeerKey}
                type="button"
              >
                I verified these fingerprints; trust new keys
              </button>
            </div>
          )}
        </section>
      )}
      {conversation.type === "group" && (
        <p className="border-b border-amber-200 bg-amber-50 px-4 py-2 text-center text-xs text-amber-900" role="note">
          Group-message encryption is not implemented. No group ciphertext will be acknowledged.
        </p>
      )}

      <div
        className="relative flex-1 overflow-y-auto px-4 py-6 sm:px-8"
        onScroll={trackScroll}
        ref={messageListRef}
      >
        <div className="pointer-events-none absolute inset-0 opacity-30 [background-image:radial-gradient(#d7e3da_0.7px,transparent_0.7px)] [background-size:20px_20px]" />
        <div className="relative mx-auto flex min-h-full max-w-3xl flex-col justify-end gap-3">
          {isLoading && messages.length === 0 && (
            <div className="flex items-center justify-center gap-2 py-12 text-sm text-slate-400" role="status">
              <LoaderCircle aria-hidden="true" className="animate-spin" size={17} />
              Loading messages...
            </div>
          )}
          {error && messages.length === 0 && (
            <div className="py-10 text-center">
              <p className="text-sm text-red-700" role="alert">
                Couldn&apos;t load messages. {error.message}
              </p>
              <button
                className="mt-3 inline-flex items-center gap-2 rounded-lg border border-slate-200 bg-white px-3 py-2 text-sm font-medium text-slate-700 hover:bg-slate-50"
                onClick={onRetry}
                type="button"
              >
                <RotateCw aria-hidden="true" size={15} />
                Retry
              </button>
            </div>
          )}
          {!isLoading && !error && messages.length === 0 && pendingSubmissions.length === 0 && (
            <p className="py-12 text-center text-sm text-slate-400">
              No messages yet.
            </p>
          )}
          {error && messages.length > 0 && (
            <p className="rounded-lg bg-red-50 px-3 py-2 text-center text-xs text-red-700" role="alert">
              Sync failed. Stored messages remain available. {error.message}
            </p>
          )}
          {messages.map((message) => (
            <MessageBubble
              currentUserId={currentUserId}
              key={message.id}
              message={message}
            />
          ))}
          {pendingSubmissions.map((submission) => (
            <div className="flex justify-end" key={submission.clientMessageId}>
              <div className="max-w-[min(82%,42rem)] rounded-2xl rounded-br-md border border-amber-200 bg-amber-50 px-4 py-2.5 text-slate-800 shadow-sm">
                <p className="text-[13.5px] leading-[1.65] break-words whitespace-pre-wrap">
                  {submission.plaintext}
                </p>
                <p className="mt-1 text-[10px] text-amber-800">
                  Not confirmed by the server. Retrying uses the same encrypted payload and client ID.
                </p>
                <button
                  className="mt-2 rounded-md border border-amber-300 bg-white px-2.5 py-1 text-xs font-semibold text-amber-900 disabled:opacity-50"
                  disabled={!canRetryPending || retryingSubmissionId !== null}
                  onClick={() => void retrySubmission(submission)}
                  type="button"
                >
                  {retryingSubmissionId === submission.clientMessageId
                    ? "Retrying..."
                    : "Retry pending send"}
                </button>
              </div>
            </div>
          ))}
        </div>
        {showLatest && (
          <button
            className="sticky bottom-2 left-1/2 z-10 rounded-full border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 shadow"
            onClick={() => {
              shouldFollowLatest.current = true;
              if (messageListRef.current) {
                messageListRef.current.scrollTop = messageListRef.current.scrollHeight;
              }
              setShowLatest(false);
            }}
            type="button"
          >
            New messages · latest
          </button>
        )}
      </div>

      <div className="shrink-0 border-t border-slate-200/70 bg-white px-3 py-3 sm:px-6 sm:py-4">
        {pendingSendError && (
          <p className="mx-auto mb-2 max-w-3xl text-xs text-red-700" role="alert">
            Pending send: {pendingSendError}
          </p>
        )}
        <div className="mx-auto flex max-w-3xl items-end gap-2.5">
          <MessageComposer disabledReason={sendBlockedReason} onSend={onSend} />
        </div>
      </div>
    </div>
  );
}
