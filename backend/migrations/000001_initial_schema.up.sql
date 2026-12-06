CREATE TABLE users (
    id UUID PRIMARY KEY,
    email TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    disabled_at TIMESTAMPTZ NULL,
    CONSTRAINT users_email_lowercase CHECK (email = LOWER(email)),
    CONSTRAINT users_email_not_empty CHECK (LENGTH(TRIM(email)) > 0)
);

CREATE TABLE devices (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    device_name TEXT NOT NULL,
    identity_key_public BYTEA NOT NULL,
    registration_id INTEGER NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ NULL,
    revoked_at TIMESTAMPTZ NULL,
    CONSTRAINT devices_device_name_not_empty CHECK (LENGTH(TRIM(device_name)) > 0),
    CONSTRAINT devices_identity_key_public_not_empty CHECK (OCTET_LENGTH(identity_key_public) > 0),
    CONSTRAINT devices_registration_id_positive CHECK (registration_id > 0),
    CONSTRAINT devices_id_user_id_unique UNIQUE (id, user_id)
);

CREATE INDEX devices_user_id_idx ON devices (user_id);
CREATE INDEX devices_active_user_id_idx ON devices (user_id) WHERE revoked_at IS NULL;

CREATE TABLE conversations (
    id UUID PRIMARY KEY,
    type TEXT NOT NULL,
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    group_epoch BIGINT NOT NULL DEFAULT 0,
    last_message_seq BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT conversations_type_valid CHECK (type IN ('direct', 'group')),
    CONSTRAINT conversations_group_epoch_nonnegative CHECK (group_epoch >= 0),
    CONSTRAINT conversations_last_message_seq_nonnegative CHECK (last_message_seq >= 0)
);

CREATE INDEX conversations_created_by_idx ON conversations (created_by);

CREATE TABLE conversation_members (
    id UUID PRIMARY KEY,
    conversation_id UUID NOT NULL REFERENCES conversations(id) ON DELETE RESTRICT,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    role TEXT NOT NULL DEFAULT 'member',
    joined_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    left_at TIMESTAMPTZ NULL,
    CONSTRAINT conversation_members_role_valid CHECK (role IN ('owner', 'admin', 'member')),
    CONSTRAINT conversation_members_left_at_after_joined_at
        CHECK (left_at IS NULL OR left_at >= joined_at)
);

CREATE UNIQUE INDEX conversation_members_active_conversation_user_idx
    ON conversation_members (conversation_id, user_id)
    WHERE left_at IS NULL;
CREATE INDEX conversation_members_active_user_conversation_idx
    ON conversation_members (user_id, conversation_id)
    WHERE left_at IS NULL;
CREATE UNIQUE INDEX conversation_members_active_owner_idx
    ON conversation_members (conversation_id)
    WHERE role = 'owner' AND left_at IS NULL;
