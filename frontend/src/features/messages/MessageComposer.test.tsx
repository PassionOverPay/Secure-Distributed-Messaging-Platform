import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MessageComposer } from "./MessageComposer";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("MessageComposer", () => {
  it("keeps the draft and stable client message ID after failure, then clears on acceptance", async () => {
    vi.stubGlobal("crypto", {
      randomUUID: vi.fn().mockReturnValue("stable-message-id"),
    });
    const onSend = vi
      .fn()
      .mockRejectedValueOnce(new Error("network unavailable"))
      .mockResolvedValueOnce(true);
    render(<MessageComposer onSend={onSend} />);
    fireEvent.change(screen.getByRole("textbox"), {
      target: { value: "draft text" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await screen.findByRole("alert");
    expect((screen.getByRole("textbox") as HTMLInputElement).value).toBe("draft text");

    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => {
      expect((screen.getByRole("textbox") as HTMLInputElement).value).toBe("");
    });
    expect(onSend.mock.calls.map((call) => call[1])).toEqual([
      "stable-message-id",
      "stable-message-id",
    ]);
  });
});
