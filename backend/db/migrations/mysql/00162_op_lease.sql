-- +goose Up
-- WHOSE JOB A ROW OF THE QUEUE IS (internal/ops lease.go, docs/BACKEND.md ->
-- When the server stops). Additive: every row there is stays as it was, with
-- no owner, and is taken up as before.
--
--   owner        the claim that is working on the row, '' for nobody. Every
--                write a job makes to its row names it, so two servers on one
--                database never both carry a job out.
--   lease_until  when the row may be taken from its owner: the server working
--                on it moves it forward every few seconds.
--   crashes      how many times in a row the server died under the job before
--                it got any further; at five it is not started by itself any
--                more.
--   furthest     how far the runs before had got (bytes or objects), which is
--                what "any further" is measured from.
--
ALTER TABLE pending_ops ADD COLUMN owner VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE pending_ops ADD COLUMN lease_until DATETIME(6) NULL DEFAULT NULL;
ALTER TABLE pending_ops ADD COLUMN crashes BIGINT NOT NULL DEFAULT 0;
ALTER TABLE pending_ops ADD COLUMN furthest BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE pending_ops DROP COLUMN furthest;
ALTER TABLE pending_ops DROP COLUMN crashes;
ALTER TABLE pending_ops DROP COLUMN lease_until;
ALTER TABLE pending_ops DROP COLUMN owner;
