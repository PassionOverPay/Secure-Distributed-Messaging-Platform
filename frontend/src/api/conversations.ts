import { apiRequest } from "./client";
import type {
  Conversation,
  CreateConversationRequest,
} from "../types/conversations";

export function listConversations(): Promise<Conversation[]> {
  return apiRequest<Conversation[]>("/conversations", { authenticated: true });
}

export function createConversation(
  request: CreateConversationRequest,
): Promise<Conversation> {
  return apiRequest<Conversation>("/conversations", {
    method: "POST",
    body: request,
    authenticated: true,
  });
}

export function getConversation(conversationId: string): Promise<Conversation> {
  return apiRequest<Conversation>(
    `/conversations/${encodeURIComponent(conversationId)}`,
    { authenticated: true },
  );
}
