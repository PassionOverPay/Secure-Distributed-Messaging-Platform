import { afterEach, describe, expect, it, vi } from "vitest";
import {
  startRealtimeConnection,
  type RealtimeSocket,
} from "./realtime";

class FakeSocket implements RealtimeSocket {
  readyState = 1;
  onopen: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent<string>) => void) | null = null;
  onclose: ((event: CloseEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;

  close(): void {
    this.onclose?.(new CloseEvent("close"));
  }
}

afterEach(() => {
  vi.useRealTimers();
});

describe("WebSocket realtime connection", () => {
  it("gets a fresh ticket after a bounded reconnect and cleans up on stop", async () => {
    vi.useFakeTimers();
    const tickets = vi
      .fn()
      .mockResolvedValueOnce("one-time-ticket-1")
      .mockResolvedValueOnce("one-time-ticket-2");
    const sockets: FakeSocket[] = [];
    const urls: string[] = [];
    const cleanup = startRealtimeConnection({
      getTicket: tickets,
      urlForTicket: (ticket) => `wss://api.example.test/ws?ticket=${ticket}`,
      createSocket: (url) => {
        urls.push(url);
        const socket = new FakeSocket();
        sockets.push(socket);
        return socket;
      },
      onMessage: vi.fn(),
    });

    await vi.runOnlyPendingTimersAsync();
    expect(tickets).toHaveBeenCalledTimes(1);
    expect(urls).toEqual([
      "wss://api.example.test/ws?ticket=one-time-ticket-1",
    ]);

    sockets[0].onclose?.(new CloseEvent("close"));
    await vi.advanceTimersByTimeAsync(499);
    expect(tickets).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    await Promise.resolve();
    expect(tickets).toHaveBeenCalledTimes(2);
    expect(urls[1]).toBe(
      "wss://api.example.test/ws?ticket=one-time-ticket-2",
    );

    cleanup();
    expect(sockets[1].onmessage).toBeNull();
    expect(sockets[1].onclose).toBeNull();
  });

  it("accepts only backend message.created payloads and exposes server.ready", async () => {
    const socket = new FakeSocket();
    const onMessage = vi.fn();
    const onStatus = vi.fn();
    const cleanup = startRealtimeConnection({
      getTicket: vi.fn().mockResolvedValue("ticket"),
      createSocket: () => socket,
      urlForTicket: (ticket) => ticket,
      onMessage,
      onStatus,
    });
    await Promise.resolve();

    socket.onmessage?.({
      data: JSON.stringify({ type: "server.ready", payload: null }),
    } as MessageEvent<string>);
    socket.onmessage?.({
      data: JSON.stringify({
        type: "message.created",
        payload: {
          id: "message-id",
          conversation_id: "conversation-id",
          sequence_number: 1,
          sender_user_id: "sender-id",
          sender_device_id: "sender-device",
          ciphertext: "opaque-base64",
          message_type: "content",
          protocol_version: 1,
          created_at: "2026-12-01T10:00:00Z",
        },
      }),
    } as MessageEvent<string>);
    socket.onmessage?.({
      data: JSON.stringify({ type: "message.unknown", payload: {} }),
    } as MessageEvent<string>);

    expect(onStatus).toHaveBeenCalledWith(true);
    expect(onMessage).toHaveBeenCalledTimes(1);
    expect(onMessage.mock.calls[0][0].id).toBe("message-id");
    cleanup();
  });
});
