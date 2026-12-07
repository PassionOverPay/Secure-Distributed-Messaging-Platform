import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Conversation } from "../../types/conversations";
import { CreateConversationDialog } from "./CreateConversationDialog";

const userId = "00000000-0000-4000-8000-000000000001";
const participantId = "00000000-0000-4000-8000-000000000002";
const createdConversation: Conversation = {
  id: "created-conversation",
  type: "direct",
  created_by: userId,
  created_at: "2026-12-01T10:00:00Z",
  group_epoch: 0,
  last_message_seq: 0,
  participants: [
    { user_id: userId, role: "owner" },
    { user_id: participantId, role: "member" },
  ],
};

afterEach(cleanup);

describe("CreateConversationDialog", () => {
  it("creates a direct conversation with the backend request shape", async () => {
    const onCreate = vi.fn().mockResolvedValue(createdConversation);
    const onClose = vi.fn();
    render(
      <CreateConversationDialog
        isCreating={false}
        onClose={onClose}
        onCreate={onCreate}
        userId={userId}
      />,
    );

    fireEvent.change(screen.getByRole("textbox", { name: "Participant UUID" }), {
      target: { value: participantId },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "Create conversation" }),
    );

    await waitFor(() => {
      expect(onCreate).toHaveBeenCalledWith({
        type: "direct",
        participant_ids: [participantId],
      });
    });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("creates groups without sending an unsupported group name", async () => {
    const onCreate = vi.fn().mockResolvedValue({
      ...createdConversation,
      type: "group",
    });
    render(
      <CreateConversationDialog
        isCreating={false}
        onClose={vi.fn()}
        onCreate={onCreate}
        userId={userId}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /^group$/ }));
    fireEvent.change(
      screen.getByRole("textbox", { name: "Participant UUIDs" }),
      { target: { value: `${participantId}\n00000000-0000-4000-8000-000000000003` } },
    );
    fireEvent.click(
      screen.getByRole("button", { name: "Create conversation" }),
    );

    await waitFor(() => {
      expect(onCreate).toHaveBeenCalledWith({
        type: "group",
        participant_ids: [
          participantId,
          "00000000-0000-4000-8000-000000000003",
        ],
      });
    });
  });

  it("rejects invalid UUIDs without calling the API", async () => {
    const onCreate = vi.fn();
    render(
      <CreateConversationDialog
        isCreating={false}
        onClose={vi.fn()}
        onCreate={onCreate}
        userId={userId}
      />,
    );

    fireEvent.change(screen.getByRole("textbox", { name: "Participant UUID" }), {
      target: { value: "not-a-uuid" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "Create conversation" }),
    );

    expect((await screen.findByRole("alert")).textContent).toContain("valid UUID");
    expect(onCreate).not.toHaveBeenCalled();
  });
});
