import { getWebSocketURL } from "../../api/client";
import { createWebSocketTicket } from "../../api/messages";
import type { SyncMessage } from "../../types/messaging";
import { isSyncMessage } from "./message-sync";

interface RealtimeEnvelope {
  type: string;
  payload?: unknown;
}

export interface RealtimeSocket {
  readyState: number;
  onopen: ((event: Event) => void) | null;
  onmessage: ((event: MessageEvent) => void) | null;
  onclose: ((event: CloseEvent) => void) | null;
  onerror: ((event: Event) => void) | null;
  close(): void;
}

interface RealtimeOptions {
  getTicket?: () => Promise<string>;
  createSocket?: (url: string) => RealtimeSocket;
  urlForTicket?: (ticket: string) => string;
  onMessage: (message: SyncMessage) => void | Promise<void>;
  onStatus?: (connected: boolean, error?: string) => void;
  schedule?: typeof setTimeout;
  cancelSchedule?: typeof clearTimeout;
}

const initialRetryDelay = 500;
const maximumRetryDelay = 30_000;

export function startRealtimeConnection(options: RealtimeOptions): () => void {
  const getTicket = options.getTicket ?? (async () => (await createWebSocketTicket()).ticket);
  const createSocket =
    options.createSocket ?? ((url) => new WebSocket(url));
  const urlForTicket = options.urlForTicket ?? getWebSocketURL;
  const schedule = options.schedule ?? setTimeout;
  const cancelSchedule = options.cancelSchedule ?? clearTimeout;
  let active = true;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;
  let stableConnectionTimer: ReturnType<typeof setTimeout> | undefined;
  let socket: RealtimeSocket | undefined;
  let retryDelay = initialRetryDelay;

  function reconnect(): void {
    if (!active || retryTimer !== undefined) {
      return;
    }
    const delay = retryDelay;
    retryDelay = Math.min(retryDelay * 2, maximumRetryDelay);
    retryTimer = schedule(() => {
      retryTimer = undefined;
      void connect();
    }, delay);
  }

  async function connect(): Promise<void> {
    if (!active) {
      return;
    }
    try {
      const ticket = await getTicket();
      if (!active) {
        return;
      }
      if (!ticket) {
        throw new Error("The API did not return a WebSocket ticket.");
      }
      socket = createSocket(urlForTicket(ticket));
      const currentSocket = socket;
      currentSocket.onopen = () => {
        options.onStatus?.(true);
        stableConnectionTimer = schedule(() => {
          stableConnectionTimer = undefined;
          retryDelay = initialRetryDelay;
        }, 10_000);
      };
      currentSocket.onmessage = (event) => {
        let envelope: RealtimeEnvelope;
        try {
          if (typeof event.data !== "string") {
            throw new Error("Invalid WebSocket event data.");
          }
          const parsed: unknown = JSON.parse(event.data);
          if (
            !parsed ||
            typeof parsed !== "object" ||
            typeof (parsed as { type?: unknown }).type !== "string"
          ) {
            throw new Error("Invalid WebSocket event envelope.");
          }
          envelope = parsed as RealtimeEnvelope;
        } catch {
          options.onStatus?.(false, "The realtime server sent an invalid event.");
          currentSocket.close();
          return;
        }
        if (envelope.type === "server.ready") {
          options.onStatus?.(true);
        } else if (envelope.type === "message.created" && isSyncMessage(envelope.payload)) {
          void Promise.resolve(options.onMessage(envelope.payload))
            .then(() => options.onStatus?.(true))
            .catch((error: unknown) => {
              const reason =
                error instanceof Error
                  ? error.message
                  : "The incoming message failed local verification.";
              options.onStatus?.(true, `A realtime message was not acknowledged: ${reason}`);
            });
        } else if (envelope.type === "message.created") {
          options.onStatus?.(false, "The realtime server sent an invalid message event.");
          currentSocket.close();
        }
      };
      currentSocket.onclose = () => {
        if (socket === currentSocket) {
          if (stableConnectionTimer !== undefined) {
            cancelSchedule(stableConnectionTimer);
            stableConnectionTimer = undefined;
          }
          socket = undefined;
          options.onStatus?.(false);
          reconnect();
        }
      };
      currentSocket.onerror = () => currentSocket.close();
    } catch {
      options.onStatus?.(false, "Realtime connection is temporarily unavailable.");
      reconnect();
    }
  }

  void connect();

  return () => {
    active = false;
    if (retryTimer !== undefined) {
      cancelSchedule(retryTimer);
      retryTimer = undefined;
    }
    if (stableConnectionTimer !== undefined) {
      cancelSchedule(stableConnectionTimer);
      stableConnectionTimer = undefined;
    }
    if (socket) {
      socket.onopen = null;
      socket.onmessage = null;
      socket.onclose = null;
      socket.onerror = null;
      socket.close();
      socket = undefined;
    }
  };
}
