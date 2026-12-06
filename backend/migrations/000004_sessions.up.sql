CREATE TABLE sessions (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL,
    device_id UUID NOT NULL,
    access_token_hash BYTEA NOT NULL,
    access_expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ NULL,
    CONSTRAINT sessions_user_fk
        FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
    CONSTRAINT sessions_device_user_fk
        FOREIGN KEY (device_id, user_id) REFERENCES devices(id, user_id) ON DELETE RESTRICT,
    CONSTRAINT sessions_access_token_hash_length
        CHECK (OCTET_LENGTH(access_token_hash) = 32),
    CONSTRAINT sessions_expiration_valid
        CHECK (access_expires_at > created_at AND expires_at >= access_expires_at)
);

CREATE UNIQUE INDEX sessions_access_token_hash_idx
    ON sessions (access_token_hash);
CREATE INDEX sessions_active_user_idx
    ON sessions (user_id, expires_at)
    WHERE revoked_at IS NULL;
CREATE INDEX sessions_active_device_idx
    ON sessions (device_id, expires_at)
    WHERE revoked_at IS NULL;

CREATE TABLE session_refresh_tokens (
    id UUID PRIMARY KEY,
    session_id UUID NOT NULL,
    family_id UUID NOT NULL,
    token_hash BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ NULL,
    revoked_at TIMESTAMPTZ NULL,
    replaced_by_token_id UUID NULL,
    CONSTRAINT session_refresh_tokens_session_fk
        FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE RESTRICT,
    CONSTRAINT session_refresh_tokens_id_session_family_unique
        UNIQUE (id, session_id, family_id),
    CONSTRAINT session_refresh_tokens_replacement_fk
        FOREIGN KEY (replaced_by_token_id, session_id, family_id)
        REFERENCES session_refresh_tokens (id, session_id, family_id) ON DELETE RESTRICT,
    CONSTRAINT session_refresh_tokens_token_hash_length
        CHECK (OCTET_LENGTH(token_hash) = 32),
    CONSTRAINT session_refresh_tokens_expiration_valid
        CHECK (expires_at > created_at),
    CONSTRAINT session_refresh_tokens_replaces_different_token
        CHECK (replaced_by_token_id IS NULL OR replaced_by_token_id <> id)
);

CREATE UNIQUE INDEX session_refresh_tokens_token_hash_idx
    ON session_refresh_tokens (token_hash);
CREATE INDEX session_refresh_tokens_session_id_idx
    ON session_refresh_tokens (session_id);
CREATE INDEX session_refresh_tokens_family_id_idx
    ON session_refresh_tokens (family_id);
CREATE UNIQUE INDEX session_refresh_tokens_one_unconsumed_family_idx
    ON session_refresh_tokens (family_id)
    WHERE consumed_at IS NULL AND revoked_at IS NULL;
