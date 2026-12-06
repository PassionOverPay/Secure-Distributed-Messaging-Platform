CREATE TABLE messages (
    id UUID PRIMARY KEY,
    conversation_id UUID NOT NULL,
    sequence_number BIGINT NOT NULL,
    sender_user_id UUID NOT NULL,
    sender_device_id UUID NOT NULL,
    client_message_id UUID NOT NULL,
    message_type TEXT NOT NULL,
    ciphertext BYTEA NOT NULL,
    sender_key_id UUID NULL,
    group_epoch BIGINT NULL,
    recipient_device_id UUID NULL,
    protocol_version INTEGER NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT messages_conversation_fk
        FOREIGN KEY (conversation_id) REFERENCES conversations(id) ON DELETE RESTRICT,
    CONSTRAINT messages_sender_device_user_fk
        FOREIGN KEY (sender_device_id, sender_user_id) REFERENCES devices(id, user_id) ON DELETE RESTRICT,
    -- Application code must verify the recipient device belongs to an active conversation member.
    CONSTRAINT messages_recipient_device_fk
        FOREIGN KEY (recipient_device_id) REFERENCES devices(id) ON DELETE RESTRICT,
    CONSTRAINT messages_client_message_unique UNIQUE (sender_device_id, client_message_id),
    CONSTRAINT messages_type_valid
        CHECK (message_type IN ('content', 'sender_key_distribution', 'system')),
    CONSTRAINT messages_sender_key_distribution_recipient_required
        CHECK (message_type <> 'sender_key_distribution' OR recipient_device_id IS NOT NULL),
    CONSTRAINT messages_ciphertext_not_empty CHECK (OCTET_LENGTH(ciphertext) > 0),
    CONSTRAINT messages_sequence_positive CHECK (sequence_number > 0),
    CONSTRAINT messages_group_epoch_nonnegative CHECK (group_epoch IS NULL OR group_epoch >= 0),
    CONSTRAINT messages_protocol_version_positive CHECK (protocol_version > 0)
);

CREATE UNIQUE INDEX messages_conversation_sequence_idx
    ON messages (conversation_id, sequence_number DESC);

CREATE TABLE message_receipts (
    message_id UUID NOT NULL,
    user_id UUID NOT NULL,
    delivered_at TIMESTAMPTZ NULL,
    read_at TIMESTAMPTZ NULL,
    CONSTRAINT message_receipts_pkey PRIMARY KEY (message_id, user_id),
    CONSTRAINT message_receipts_read_requires_delivery
        CHECK (read_at IS NULL OR delivered_at IS NOT NULL),
    CONSTRAINT message_receipts_message_fk
        FOREIGN KEY (message_id) REFERENCES messages(id) ON DELETE RESTRICT,
    CONSTRAINT message_receipts_user_fk
        FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT
);

CREATE TABLE message_deliveries (
    message_id UUID NOT NULL,
    device_id UUID NOT NULL,
    delivered_at TIMESTAMPTZ NULL,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    last_attempt_at TIMESTAMPTZ NULL,
    CONSTRAINT message_deliveries_pkey PRIMARY KEY (message_id, device_id),
    CONSTRAINT message_deliveries_message_fk
        FOREIGN KEY (message_id) REFERENCES messages(id) ON DELETE RESTRICT,
    CONSTRAINT message_deliveries_device_fk
        FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE RESTRICT,
    CONSTRAINT message_deliveries_attempt_count_nonnegative CHECK (attempt_count >= 0)
);

CREATE INDEX message_deliveries_pending_device_idx
    ON message_deliveries (device_id, message_id)
    WHERE delivered_at IS NULL;
CREATE INDEX message_deliveries_pending_message_idx
    ON message_deliveries (message_id)
    WHERE delivered_at IS NULL;
