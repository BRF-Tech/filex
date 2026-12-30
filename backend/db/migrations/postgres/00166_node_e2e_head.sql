-- +goose Up
-- How a file of an encrypted folder starts, kept in the catalogue. See
-- sqlite/00166_node_e2e_head.sql for the model: 'p:<fingerprint>' the file is
-- not encrypted, 'c:<fingerprint>' it is, NULL when nobody looked.
ALTER TABLE nodes ADD COLUMN IF NOT EXISTS e2e_head TEXT;

-- +goose Down
ALTER TABLE nodes DROP COLUMN IF EXISTS e2e_head;
