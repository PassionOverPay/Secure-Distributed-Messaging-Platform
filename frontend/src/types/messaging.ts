export interface SyncMessage {
  id: string;
  conversation_id: string;
  sequence_number: number;
  sender_user_id: string;
  sender_device_id: string;
  ciphertext: string;
  message_type: "content" | "sender_key_distribution";
  protocol_version: number;
  group_epoch?: number;
  sender_key_id?: string;
  created_at: string;
}

export interface SyncPage {
  messages: SyncMessage[];
  next_cursor: number;
  has_more: boolean;
}

export interface AcknowledgementResult {
  acknowledged_count: number;
  acknowledged_message_ids: string[];
}

export interface MessageSubmissionResponse {
  id: string;
  conversation_id: string;
  client_message_id: string;
  sequence_number: number;
  created_at: string;
}

export interface MessageSubmissionInput {
  client_message_id: string;
  ciphertext: Uint8Array;
  recipient_device_ids: string[];
  protocol_version: number;
}
