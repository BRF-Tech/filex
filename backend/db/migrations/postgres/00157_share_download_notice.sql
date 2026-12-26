-- +goose Up
-- "TELL ME WHEN IT IS DOWNLOADED": the first download of a public link is told
-- to the person who made it, when they asked for that as they made the link.
--
-- download_notice: 0 = not asked for (every link from before this), 1 = asked
-- for and not told yet, 2 = told. The move from 1 to 2 is one statement
-- (Store.ClaimShareDownloadNotice), so two downloads that start together make
-- one notification.
ALTER TABLE shares ADD COLUMN IF NOT EXISTS download_notice INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE shares DROP COLUMN IF EXISTS download_notice;
