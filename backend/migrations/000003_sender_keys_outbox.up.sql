CREATE TABLE sender_key_distributions (
    id UUID PRIMARY KEY,
    conversation_id UUID NOT NULL,
    group_epoch BIGINT NOT NULL,
    sender_device_id UUID NOT NULL,
    recipient_device_id UUID NOT NULL,
    sender_key_id UUID NOT NULL,
    distribution_message_id UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT sender_key_distributions_conversation_fk
        FOREIGN KEY (conversation_id) REFERENCES conversations(id) ON DELETE RESTRICT,
    CONSTRAINT sender_key_distributions_sender_device_fk
        FOREIGN KEY (sender_device_id) REFERENCES devices(id) ON DELETE RESTRICT,
    CONSTRAINT sender_key_distributions_recipient_device_fk
        FOREIGN KEY (recipient_device_id) REFERENCES devices(id) ON DELETE RESTRICT,
    CONSTRAINT sender_key_distributions_message_fk
        FOREIGN KEY (distribution_message_id) REFERENCES messages(id) ON DELETE RESTRICT,
    CONSTRAINT sender_key_distributions_message_unique UNIQUE (distribution_message_id),
    CONSTRAINT sender_key_distributions_group_epoch_nonnegative CHECK (group_epoch >= 0),
    CONSTRAINT sender_key_distributions_devices_different
        CHECK (sender_device_id <> recipient_device_id),
    CONSTRAINT sender_key_distributions_recipient_unique
        UNIQUE (conversation_id, group_epoch, sender_device_id, recipient_device_id)
);

CREATE INDEX sender_key_distributions_recipient_lookup_idx
    ON sender_key_distributions (recipient_device_id, conversation_id, group_epoch);

CREATE TABLE outbox_events (
    id UUID PRIMARY KEY,
    event_type TEXT NOT NULL,
    aggregate_id UUID NOT NULL,
    payload JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at TIMESTAMPTZ NULL,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT outbox_events_event_type_not_empty
        CHECK (event_type ~ '[^[:space:]]'),
    CONSTRAINT outbox_events_payload_object
        CHECK (JSONB_TYPEOF(payload) = 'object'),
    CONSTRAINT outbox_events_attempt_count_nonnegative CHECK (attempt_count >= 0)
);

CREATE INDEX outbox_events_unpublished_available_idx
    ON outbox_events (available_at, id)
    WHERE published_at IS NULL;
