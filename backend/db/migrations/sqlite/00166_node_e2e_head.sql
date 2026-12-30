-- +goose Up
-- HOW A FILE OF AN ENCRYPTED FOLDER STARTS, KEPT IN THE CATALOGUE (#630).
--
-- WebDAV, SFTP, FTP, NFS and S3 write what they are sent, so an end-to-end
-- encrypted folder can hold a file that is not encrypted. The server says which
-- (`plaintext: true` on the row) from the file's first bytes, and a listing
-- must not open every file it shows.
--
--   e2e_head  'p:<fingerprint>' the file is not encrypted, 'c:<fingerprint>' it
--             is; fingerprint is the content that was looked at (the etag, or
--             size and date: model.Node.ContentFingerprint). Another content
--             than the row's own is no answer, and the file is looked at again.
--             NULL: nobody looked. Only files of encrypted folders are.
--
-- Read only for the rows a listing returns (Store.NodeE2EHeads), never in the
-- common node column list.
ALTER TABLE nodes ADD COLUMN e2e_head TEXT;

-- +goose Down
ALTER TABLE nodes DROP COLUMN e2e_head;
