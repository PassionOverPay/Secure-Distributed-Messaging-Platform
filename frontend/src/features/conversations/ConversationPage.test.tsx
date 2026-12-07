import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Conversation } from "../../types/conversations";
import { ConversationPage } from "./ConversationPage";

const mocks = vi.hoisted(() => ({
  createConversation: vi.fn(),
  getConversation: vi.fn(),
  listConversations: vi.fn(),
}));

vi.mock("../../api/conversations", () => mocks);
vi.mock("../messages/message-sync", () => ({
  acknowledgeStoredMessages: vi.fn(),
  syncPendingMessages: vi.fn().mockResolvedValue([]),
}));
vi.mock("../messages/realtime", () => ({
  startRealtimeConnection: vi.fn(() => vi.fn()),
}));
vi.mock("../auth/AuthProvider", () => ({
  useAuth: () => ({
    user: {
      id: "00000000-0000-4000-8000-000000000001",
      email: "alice@example.test",
    },
    logout: vi.fn(),
    error: null,
  }),
}));

const userId = "00000000-0000-4000-8000-000000000001";
const participantId = "00000000-0000-4000-8000-000000000002";
const conversation: Conversation = {
  id: "conversation-1",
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

function renderPage() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <ConversationPage />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  mocks.createConversation.mockReset();
  mocks.getConversation.mockReset();
  mocks.listConversations.mockReset();
  mocks.listConversations.mockResolvedValue([]);
  mocks.getConversation.mockResolvedValue(conversation);
});

afterEach(cleanup);

describe("ConversationPage", () => {
  it("creates and selects a conversation, then refreshes the list cache", async () => {
    mocks.createConversation.mockResolvedValue(conversation);
    renderPage();

    await screen.findByText(/no conversations yet/i);
    fireEvent.click(
      screen.getByRole("button", { name: "New conversation" }),
    );
    fireEvent.change(screen.getByRole("textbox", { name: "Participant UUID" }), {
      target: { value: participantId },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "Create conversation" }),
    );

    expect(
      await screen.findByRole("heading", { name: "Direct conversation" }),
    ).toBeTruthy();
    expect(mocks.createConversation).toHaveBeenCalledTimes(1);
    expect(mocks.createConversation.mock.calls[0][0]).toEqual({
      type: "direct",
      participant_ids: [participantId],
    });
    await waitFor(() => {
      expect(mocks.listConversations).toHaveBeenCalledTimes(2);
    });
  });

  it("selects an existing direct conversation instead of creating a duplicate", async () => {
    mocks.listConversations.mockResolvedValue([conversation]);
    renderPage();

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Direct conversation, 2 participants",
      }),
    );
    expect(
      await screen.findByRole("heading", { name: "Direct conversation" }),
    ).toBeTruthy();
    expect(mocks.getConversation).toHaveBeenCalledWith(conversation.id);

    fireEvent.click(screen.getByRole("button", { name: /^New$/ }));
    fireEvent.change(screen.getByRole("textbox", { name: "Participant UUID" }), {
      target: { value: participantId },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "Create conversation" }),
    );

    await waitFor(() => {
      expect(screen.queryByRole("dialog")).toBeNull();
    });
    expect(mocks.createConversation).not.toHaveBeenCalled();
  });
});
