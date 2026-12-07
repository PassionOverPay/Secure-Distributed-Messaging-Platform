import { Send } from "lucide-react";
import { useRef, useState, type FormEvent } from "react";
import { createClientMessageId } from "../../api/messages";

interface MessageComposerProps {
  onSend: (text: string, clientMessageId: string) => Promise<boolean>;
  disabledReason?: string;
}

export function MessageComposer({ onSend, disabledReason }: MessageComposerProps) {
  const [draft, setDraft] = useState("");
  const [clientMessageId, setClientMessageId] = useState<string | null>(null);
  const [isSending, setIsSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const sendingRef = useRef(false);

  async function submitMessage(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const text = draft.trim();
    if (!text || disabledReason || sendingRef.current) {
      return;
    }
    sendingRef.current = true;
    setIsSending(true);
    setError(null);
    try {
      const submissionId = clientMessageId ?? createClientMessageId();
      setClientMessageId(submissionId);
      if (await onSend(text, submissionId)) {
        setDraft("");
        setClientMessageId(null);
      }
    } catch (sendError) {
      setError(
        sendError instanceof Error ? sendError.message : "The message could not be sent.",
      );
    } finally {
      sendingRef.current = false;
      setIsSending(false);
    }
  }

  return (
    <div className="min-w-0 flex-1">
      {disabledReason && (
        <p className="mb-2 text-xs leading-5 text-amber-800" role="note">
          {disabledReason}
        </p>
      )}
      {error && (
        <p className="mb-2 text-xs leading-5 text-red-700" role="alert">
          {error}
        </p>
      )}
      <form
        className="flex min-w-0 items-center gap-2 rounded-xl border border-slate-200 bg-slate-50 p-1.5 pl-4 transition focus-within:border-emerald-600/50 focus-within:bg-white focus-within:ring-4 focus-within:ring-emerald-700/5"
        onSubmit={(event) => void submitMessage(event)}
      >
        <input
          aria-label="Write a message"
          className="h-9 min-w-0 flex-1 bg-transparent text-sm text-slate-800 outline-none placeholder:text-slate-400 disabled:cursor-not-allowed"
          disabled={Boolean(disabledReason) || isSending}
          onChange={(event) => setDraft(event.target.value)}
          placeholder={disabledReason ? "Sending is not available yet" : "Write a message"}
          value={draft}
        />
        <button
          aria-label={isSending ? "Sending message" : "Send message"}
          className="grid size-9 shrink-0 place-items-center rounded-lg bg-emerald-700 text-white shadow-sm transition hover:bg-emerald-800 disabled:cursor-not-allowed disabled:bg-slate-300"
          disabled={!draft.trim() || Boolean(disabledReason) || isSending}
          type="submit"
        >
          <Send aria-hidden="true" size={16} />
        </button>
      </form>
      {isSending && (
        <p className="mt-1 text-center text-[10px] text-slate-400" role="status">
          Sending...
        </p>
      )}
    </div>
  );
}
