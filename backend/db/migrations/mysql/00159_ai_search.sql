-- +goose Up
-- THE AI SEARCH INDEX (docs/AI-SEARCH.md).
--
-- "Search by meaning" compares a question with what files say. A model turned
-- each file's text into vectors; they are kept here, in ordinary tables: no
-- vector extension on any engine. filex reads them and compares them itself.
-- Empty until an administrator turns the feature on, and emptied when it is
-- turned off.
--
-- ai_documents: one row per file that has been looked at.
--   node_id      the file. A file deleted for good takes its rows with it
--                (ON DELETE CASCADE). Where it is and who may see it are read
--                from nodes with every search, never copied here: a moved
--                file or a changed permission needs no new index.
--   profile      which provider, address and model made the vectors. Rows of
--                another profile are never compared; they are made again.
--   content_sig  a hash of the text the vectors were made of. The same text
--                is never sent twice for one profile.
--   chunks       how many vectors the file has.
--   state        ready, or failed: the provider refused this text. It is not
--                sent again until the file or the profile changes.
--   updated_ms   unix milliseconds.
--
-- ai_vectors: one row per passage.
--   chunk        the passage's place in the file, from 0.
--   start_at, end_at
--                the passage in the extracted text, in bytes. The text itself
--                is not copied.
--   vec          the vector: one signed byte per dimension.
CREATE TABLE IF NOT EXISTS ai_documents (
    node_id      BIGINT NOT NULL PRIMARY KEY,
    profile      VARCHAR(64) NOT NULL DEFAULT '',
    content_sig  VARCHAR(64) NOT NULL DEFAULT '',
    chunks       INT NOT NULL DEFAULT 0,
    state        VARCHAR(16) NOT NULL DEFAULT '',
    updated_ms   BIGINT NOT NULL DEFAULT 0,
    INDEX idx_ai_documents_profile (profile, state, node_id),
    CONSTRAINT fk_ai_documents_node FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS ai_vectors (
    node_id      BIGINT NOT NULL,
    chunk        INT NOT NULL,
    start_at     INT NOT NULL DEFAULT 0,
    end_at       INT NOT NULL DEFAULT 0,
    vec          BLOB NOT NULL,
    PRIMARY KEY (node_id, chunk),
    CONSTRAINT fk_ai_vectors_document FOREIGN KEY (node_id) REFERENCES ai_documents(node_id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE IF EXISTS ai_vectors;
DROP TABLE IF EXISTS ai_documents;
