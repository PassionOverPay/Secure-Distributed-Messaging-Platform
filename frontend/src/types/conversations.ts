export type ConversationType = "direct" | "group";

export interface ConversationParticipant {
  user_id: string;
  role: string;
}

export interface Conversation {
  id: string;
  type: ConversationType;
  created_by: string;
  created_at: string;
  group_epoch: number;
  last_message_seq: number;
  participants: ConversationParticipant[];
}

export interface CreateConversationRequest {
  type: ConversationType;
  participant_ids: string[];
}

export interface KeyDirectoryDevice {
  user_id: string;
  device_id: string;
  identity_key_public: string;
  encryption_key_public: string;
  identity_fingerprint: string;
  encryption_fingerprint: string;
}

export interface KeyDirectory {
  conversation_id: string;
  requester_device_id: string;
  recipient: KeyDirectoryDevice;
}
