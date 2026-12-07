ALTER TABLE devices
    ADD COLUMN encryption_key_public BYTEA NULL,
    ADD CONSTRAINT devices_encryption_key_public_length
        CHECK (
            encryption_key_public IS NULL
            OR OCTET_LENGTH(encryption_key_public) = 65
        );
