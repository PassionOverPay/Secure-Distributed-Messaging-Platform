import { LoaderCircle, RotateCw } from "lucide-react";
import { Avatar } from "../../components/Avatar";
import type { Conversation } from "../../types/conversations";

interface ConversationListProps {
  conversations: Conversation[];
  selectedId: string | null;
  search: string;
  isLoading: boolean;
  error: Error | null;
  onSelect: (conversationId: string) => void;
  onRetry: () => void;
}

function getTitle(conversation: Conversation): string {
  return conversation.type === "group"
    ? "Group conversation"
    : "Direct conversation";
}

function getParticipantSummary(conversation: Conversation): string {
  const count = conversation.participants.length;
  return `${count} ${count === 1 ? "participant" : "participants"}`;
}

function formatCreatedAt(value: string): string {
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? ""
    : date.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

export function ConversationList({
  conversations,
  selectedId,
  search,
  isLoading,
  error,
  onSelect,
  onRetry,
}: ConversationListProps) {
  if (isLoading && conversations.length === 0) {
    return (
      <div
        aria-label="Loading conversations"
        className="flex items-center justify-center gap-2 px-4 py-10 text-sm text-slate-400"
        role="status"
      >
        <LoaderCircle aria-hidden="true" className="animate-spin" size={17} />
        Loading conversations...
      </div>
    );
  }

  if (error && conversations.length === 0) {
    return (
      <div className="px-3 py-8 text-center">
        <p className="text-sm text-red-700" role="alert">
          Couldn&apos;t load conversations. {error.message}
        </p>
        <button
          className="mt-3 inline-flex items-center gap-2 rounded-lg border border-slate-200 px-3 py-2 text-sm font-medium text-slate-700 hover:bg-slate-50"
          onClick={onRetry}
          type="button"
        >
          <RotateCw aria-hidden="true" size={15} />
          Retry
        </button>
      </div>
    );
  }

  if (conversations.length === 0) {
    return (
      <p className="px-3 py-10 text-center text-sm leading-6 text-slate-400">
        No conversations yet. Start one to see it here.
      </p>
    );
  }

  const normalizedSearch = search.trim().toLowerCase();
  const filteredConversations = conversations.filter((conversation) =>
    `${getTitle(conversation)} ${getParticipantSummary(conversation)}`
      .toLowerCase()
      .includes(normalizedSearch),
  );

  if (filteredConversations.length === 0) {
    return (
      <p className="px-3 py-10 text-center text-sm text-slate-400">
        No conversations match your search.
      </p>
    );
  }

  return (
    <ul aria-label="Conversation list" className="space-y-1">
      {filteredConversations.map((conversation) => (
        <li key={conversation.id}>
          <button
            aria-current={selectedId === conversation.id ? "page" : undefined}
            aria-label={`${getTitle(conversation)}, ${getParticipantSummary(conversation)}`}
            className={`flex w-full items-center gap-3 rounded-xl px-3 py-3 text-left transition ${
              selectedId === conversation.id
                ? "bg-emerald-50 ring-1 ring-emerald-700/10"
                : "hover:bg-slate-50"
            }`}
            onClick={() => onSelect(conversation.id)}
            type="button"
          >
            <Avatar
              color={conversation.type === "group" ? "#d8e6d9" : "#dce8df"}
              initials={conversation.type === "group" ? "GR" : "DM"}
              size="medium"
            />
            <span className="min-w-0 flex-1">
              <span className="block truncate text-sm font-semibold text-slate-800">
                {getTitle(conversation)}
              </span>
              <span className="mt-1 block truncate text-xs text-slate-500">
                {getParticipantSummary(conversation)}
              </span>
            </span>
            <time
              className="self-start pt-0.5 text-[10px] text-slate-400"
              dateTime={conversation.created_at}
            >
              {formatCreatedAt(conversation.created_at)}
            </time>
          </button>
        </li>
      ))}
    </ul>
  );
}
