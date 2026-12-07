import { useState, type FormEvent } from "react";
import type {
  Conversation,
  ConversationType,
  CreateConversationRequest,
} from "../../types/conversations";

const uuidPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

interface CreateConversationDialogProps {
  userId: string;
  isCreating: boolean;
  onClose: () => void;
  onCreate: (request: CreateConversationRequest) => Promise<Conversation>;
}

function getParticipantIDs(value: string, type: ConversationType): string[] {
  return (type === "direct" ? [value.trim()] : value.split(/[,\s]+/))
    .map((participantID) => participantID.trim())
    .filter(Boolean);
}

export function CreateConversationDialog({
  userId,
  isCreating,
  onClose,
  onCreate,
}: CreateConversationDialogProps) {
  const [type, setType] = useState<ConversationType>("direct");
  const [participantInput, setParticipantInput] = useState("");
  const [error, setError] = useState<string | null>(null);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError(null);
    const participantIDs = getParticipantIDs(participantInput, type);

    if (type === "direct" && participantIDs.length !== 1) {
      setError("Enter one participant UUID for a direct conversation.");
      return;
    }
    if (type === "group" && participantIDs.length === 0) {
      setError("Enter at least one participant UUID for a group.");
      return;
    }
    if (participantIDs.some((participantID) => !uuidPattern.test(participantID))) {
      setError("Every participant must have a valid UUID.");
      return;
    }

    const normalizedIDs = participantIDs.map((participantID) =>
      participantID.toLowerCase(),
    );
    if (normalizedIDs.includes(userId.toLowerCase())) {
      setError("You are already included in the conversation.");
      return;
    }
    if (new Set(normalizedIDs).size !== normalizedIDs.length) {
      setError("Each participant can only be added once.");
      return;
    }

    const request: CreateConversationRequest = {
      type,
      participant_ids: participantIDs,
    };
    try {
      await onCreate(request);
      onClose();
    } catch (createError) {
      setError(
        createError instanceof Error
          ? createError.message
          : "Could not create the conversation.",
      );
    }
  }

  return (
    <div
      className="fixed inset-0 z-30 grid place-items-center bg-slate-900/35 p-4"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget && !isCreating) {
          onClose();
        }
      }}
    >
      <section
        aria-labelledby="create-conversation-title"
        aria-modal="true"
        className="w-full max-w-md rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl"
        role="dialog"
      >
        <div className="flex items-start justify-between gap-4">
          <div>
            <h2
              className="text-lg font-semibold tracking-tight text-slate-900"
              id="create-conversation-title"
            >
              New conversation
            </h2>
            <p className="mt-1 text-sm leading-5 text-slate-500">
              Add another registered user by their UUID.
            </p>
          </div>
          <button
            aria-label="Close"
            className="rounded-lg px-2 py-1 text-sm text-slate-500 hover:bg-slate-100 disabled:opacity-50"
            disabled={isCreating}
            onClick={onClose}
            type="button"
          >
            Close
          </button>
        </div>

        <div
          aria-label="Conversation type"
          className="mt-5 grid grid-cols-2 rounded-xl bg-slate-100 p-1"
          role="group"
        >
          {(["direct", "group"] as const).map((option) => (
            <button
              aria-pressed={type === option}
              className={`rounded-lg px-3 py-2 text-sm font-medium capitalize transition ${
                type === option
                  ? "bg-white text-emerald-800 shadow-sm"
                  : "text-slate-500 hover:text-slate-800"
              }`}
              key={option}
              onClick={() => {
                setType(option);
                setError(null);
              }}
              type="button"
            >
              {option}
            </button>
          ))}
        </div>

        <form className="mt-5 space-y-4" onSubmit={(event) => void submit(event)}>
          <label className="block">
            <span className="mb-1.5 block text-sm font-medium text-slate-700">
              {type === "direct" ? "Participant UUID" : "Participant UUIDs"}
            </span>
            <textarea
              autoFocus
              className="min-h-24 w-full resize-y rounded-xl border border-slate-200 bg-slate-50 px-3 py-2.5 font-mono text-xs leading-5 text-slate-800 outline-none transition placeholder:text-slate-400 focus:border-emerald-600/50 focus:bg-white focus:ring-4 focus:ring-emerald-700/5"
              onChange={(event) => setParticipantInput(event.target.value)}
              placeholder={
                type === "direct"
                  ? "00000000-0000-4000-8000-000000000001"
                  : "One UUID per line, or comma-separated"
              }
              required
              value={participantInput}
            />
          </label>

          {type === "group" && (
            <p className="text-xs leading-5 text-slate-500">
              Group names are not supported by the current API. This will appear
              as “Group conversation.”
            </p>
          )}

          {error && (
            <p className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700" role="alert">
              {error}
            </p>
          )}

          <div className="flex justify-end gap-2 pt-1">
            <button
              className="rounded-lg px-4 py-2 text-sm font-medium text-slate-600 hover:bg-slate-100 disabled:opacity-50"
              disabled={isCreating}
              onClick={onClose}
              type="button"
            >
              Cancel
            </button>
            <button
              className="rounded-lg bg-emerald-700 px-4 py-2 text-sm font-semibold text-white hover:bg-emerald-800 disabled:cursor-not-allowed disabled:opacity-60"
              disabled={isCreating}
              type="submit"
            >
              {isCreating ? "Creating..." : "Create conversation"}
            </button>
          </div>
        </form>
      </section>
    </div>
  );
}
