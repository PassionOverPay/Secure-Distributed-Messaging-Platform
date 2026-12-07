import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Conversation } from "../../types/conversations";
import { ConversationList } from "./ConversationList";

const conversations: Conversation[] = [
  {
    id: "conversation-1",
    type: "direct",
    created_by: "00000000-0000-4000-8000-000000000001",
    created_at: "2026-12-01T10:00:00Z",
    group_epoch: 0,
    last_message_seq: 0,
    participants: [
      { user_id: "00000000-0000-4000-8000-000000000001", role: "owner" },
      { user_id: "00000000-0000-4000-8000-000000000002", role: "member" },
    ],
  },
  {
    id: "conversation-2",
    type: "group",
    created_by: "00000000-0000-4000-8000-000000000001",
    created_at: "2026-12-02T10:00:00Z",
    group_epoch: 0,
    last_message_seq: 0,
    participants: [
      { user_id: "00000000-0000-4000-8000-000000000001", role: "owner" },
      { user_id: "00000000-0000-4000-8000-000000000002", role: "member" },
      { user_id: "00000000-0000-4000-8000-000000000003", role: "member" },
    ],
  },
];

afterEach(cleanup);

function renderList(
  props: Partial<React.ComponentProps<typeof ConversationList>> = {},
) {
  const onSelect = vi.fn();
  const onRetry = vi.fn();
  render(
    <ConversationList
      conversations={[]}
      error={null}
      isLoading={false}
      onRetry={onRetry}
      onSelect={onSelect}
      search=""
      selectedId={null}
      {...props}
    />,
  );
  return { onSelect, onRetry };
}

describe("ConversationList", () => {
  it("renders real conversation summaries and selects the requested conversation", () => {
    const { onSelect } = renderList({ conversations });

    expect(screen.getByText("Direct conversation")).toBeTruthy();
    expect(screen.getByText("Group conversation")).toBeTruthy();
    expect(screen.getByText("2 participants")).toBeTruthy();
    expect(screen.getByText("3 participants")).toBeTruthy();
    expect(screen.queryByText(conversations[0].participants[1].user_id)).toBeNull();

    fireEvent.click(
      screen.getByRole("button", {
        name: "Group conversation, 3 participants",
      }),
    );
    expect(onSelect).toHaveBeenCalledWith("conversation-2");
  });

  it("shows a clear empty state", () => {
    renderList();

    expect(screen.getByText(/no conversations yet/i)).toBeTruthy();
  });

  it("shows an API error and retries the list request", () => {
    const { onRetry } = renderList({
      error: new Error("conversation service temporarily unavailable"),
    });

    expect(
      screen.getByRole("alert").textContent,
    ).toContain("conversation service temporarily unavailable");
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("shows a loading state while the list is unavailable", () => {
    renderList({ isLoading: true });

    expect(screen.getByRole("status").textContent).toContain(
      "Loading conversations",
    );
  });
});
