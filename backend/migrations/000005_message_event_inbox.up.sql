CREATE TABLE message_event_inbox (
    outbox_event_id UUID PRIMARY KEY,
    event_type TEXT NOT NULL,
    aggregate_id UUID NOT NULL,
    payload JSONB NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    processing_token UUID NULL,
    processing_until TIMESTAMPTZ NULL,
    processed_at TIMESTAMPTZ NULL,
    CONSTRAINT message_event_inbox_event_type_valid
        CHECK (event_type = 'message.created'),
    CONSTRAINT message_event_inbox_payload_object
        CHECK (JSONB_TYPEOF(payload) = 'object'),
    CONSTRAINT message_event_inbox_processing_lease_pair
        CHECK ((processing_token IS NULL) = (processing_until IS NULL)),
    CONSTRAINT message_event_inbox_processed_without_lease
        CHECK (processed_at IS NULL OR processing_token IS NULL)
);

CREATE INDEX message_event_inbox_unprocessed_idx
    ON message_event_inbox (processing_until)
    WHERE processed_at IS NULL;
