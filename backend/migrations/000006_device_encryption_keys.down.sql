ALTER TABLE devices
    DROP CONSTRAINT devices_encryption_key_public_length,
    DROP COLUMN encryption_key_public;
