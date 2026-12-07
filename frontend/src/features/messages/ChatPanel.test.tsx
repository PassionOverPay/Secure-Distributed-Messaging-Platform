import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Conversation } from "../../types/conversations";
import { ChatPanel } from "./ChatPanel";

const conversation: Conversation = {
  id: "conversation-id",
  type: "direct",
  created_by: "user-id",
  created_at: "2026-12-01T10:00:00Z",
  group_epoch: 0,
  last_message_seq: 0,
  participants: [
    { user_id: "user-id", role: "owner" },
    { user_id: "other-user", role: "member" },
  ],
};
const peerKeyStatus = {
  state: "first-contact" as const,
  directory: {
    conversation_id: "conversation-id",
    requester_device_id: "device-id",
    recipient: {
      user_id: "other-user",
      device_id: "peer-device",
      identity_key_public: "identity-key",
      encryption_key_public: "encryption-key",
      identity_fingerprint: "sha256:identity",
      encryption_fingerprint: "sha256:encryption",
    },
  },
};

function renderPanel({
  isLoading = false,
  error = null,
}: {
  isLoading?: boolean;
  error?: Error | null;
} = {}) {
  return render(
    <ChatPanel
      conversation={conversation}
      currentUserId="user-id"
      error={error}
      isLoadingPeerKeys={false}
      isLoading={isLoading}
      messages={[]}
      pendingSendError={null}
      pendingSubmissions={[]}
      onBack={vi.fn()}
      onRetry={vi.fn()}
      onRetryPending={vi.fn().mockResolvedValue(true)}
      onSend={vi.fn().mockResolvedValue(true)}
      onTrustPeerKey={vi.fn()}
      peerKeyError={null}
      peerKeyStatus={peerKeyStatus}
      realtimeConnected={false}
      realtimeError={null}
    />,
  );
}

afterEach(cleanup);

describe("ChatPanel", () => {
  it("shows loading, failure, and empty states without fake message content", () => {
    const loading = renderPanel({ isLoading: true });
    expect(screen.getByRole("status").textContent).toContain("Loading messages");
    loading.unmount();

    renderPanel({ error: new Error("offline") });
    expect(screen.getByRole("alert").textContent).toContain("offline");
    expect(screen.getByRole("button", { name: "Retry" })).toBeTruthy();
  });

  it("shows first-contact TOFU guidance and permits encrypted direct sending", () => {
    renderPanel();
    expect(
      screen.getByText(/no messages yet/i),
    ).toBeTruthy();
    expect(
      screen.getByRole("note").textContent,
    ).toContain("Compare these fingerprints");
    expect(screen.getByRole("textbox", { name: "Write a message" }).hasAttribute("disabled")).toBe(false);
  });

  it("blocks group sending and explains that group encryption is unsupported", () => {
    render(
      <ChatPanel
        conversation={{ ...conversation, type: "group" }}
        currentUserId="user-id"
        error={null}
        isLoading={false}
        isLoadingPeerKeys={false}
        messages={[]}
        onBack={vi.fn()}
        onRetry={vi.fn()}
        onRetryPending={vi.fn().mockResolvedValue(true)}
        onSend={vi.fn().mockResolvedValue(true)}
        onTrustPeerKey={vi.fn()}
        peerKeyError={null}
        peerKeyStatus={null}
        pendingSendError={null}
        pendingSubmissions={[]}
        realtimeConnected={false}
        realtimeError={null}
      />,
    );
    expect(screen.getAllByRole("note")[0].textContent).toContain("Group-message encryption is not implemented");
    expect(screen.getByRole("textbox", { name: "Write a message" }).hasAttribute("disabled")).toBe(true);
  });
});
