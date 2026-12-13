-- +goose Up
ALTER TABLE qq_media_blobs DROP CONSTRAINT qq_media_blobs_body_check;
ALTER TABLE qq_media_blobs ADD CONSTRAINT qq_media_blobs_body_check
    CHECK (octet_length(body) >= 1 AND octet_length(body) <= 10485760);

-- +goose Down
ALTER TABLE qq_media_blobs DROP CONSTRAINT qq_media_blobs_body_check;
ALTER TABLE qq_media_blobs ADD CONSTRAINT qq_media_blobs_body_check
    CHECK (octet_length(body) >= 1 AND octet_length(body) <= 5242880);
