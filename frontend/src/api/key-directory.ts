import { apiRequest } from "./client";
import type { KeyDirectory } from "../types/conversations";

export function getConversationKeyDirectory(
  conversationId: string,
): Promise<KeyDirectory> {
  return apiRequest<KeyDirectory>(
    `/conversations/${encodeURIComponent(conversationId)}/keys`,
    { authenticated: true },
  );
}
