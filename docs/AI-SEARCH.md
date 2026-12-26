# AI search and suggested tags

Two features over one model server you choose:

- **Search by meaning** - ask in your own words and find the files that are
  *about* it, even when they use other ones: "what do I owe" finds an invoice.
- **Suggested tags** - a button beside a file's tags proposes some that fit.
  A tag is added only when you pick it.

Both are **off** until an administrator turns them on, each with a switch of
its own. While they are off filex makes no request to a provider, runs no
background job for them and keeps no index. The model runs on a local
**Ollama**, on **OpenAI**, or on any server that speaks OpenAI's API. Nothing is
sent anywhere else.

The [AI assistant](AI-ASSISTANT.md) is a separate feature with its own page and
its own provider.

- [What is sent, and where](#what-is-sent-and-where)
- [Set it up](#set-it-up)
- [Searching by meaning](#searching-by-meaning)
- [Suggested tags](#suggested-tags)
- [The index](#the-index)
- [Limits](#limits)
- [API](#api)
- [Troubleshooting](#troubleshooting)

## What is sent, and where

Everything goes to **one address**, the one on the settings page, which the
page shows before you turn anything on.

| When | What is sent |
|---|---|
| Search by meaning is on, and a file is new or its text changed | the first characters of the text filex extracted from it (8,000 unless you change it) |
| Somebody searches by meaning | the words of the question |
| Somebody presses **Suggest tags** | that file's name, the first characters of its text (4,000 unless you change it), and the names of the tags that person can see |
| An administrator presses **Test the connection** | two fixed sentences; nothing of anybody's |

**Never sent:** end-to-end encrypted folders and files, the vault, files in the
trash, filex's own files, who asked, and where a file is. A file whose text filex
does not extract (a photo, a video, an archive) has nothing to send: see
[Content search](SEARCH.md#content-search) for the types that are read.

With Ollama on your own network nothing leaves it. With a hosted provider, the
text of **every** readable file on every storage goes there once search by
meaning is on, not only what people look for. Decide that before you turn it on.

## Set it up

1. **Admin → Settings → AI search** (under *File processing & integrations*). In
   a multi-tenant installation the page is the platform operator's.
2. Pick the **provider**, and give its **address** if it is not the provider's
   own.
3. If the model server is on this machine or on your own network, tick **The
   address is on my own network**. filex refuses to connect to a private address
   otherwise. The addresses where a cloud keeps its machines' credentials stay
   refused either way, and a redirect is never followed.
   An address that starts with `http://` and is not on your own network is
   unencrypted: anybody on the way can read the files' text and the key. filex says
   so and saves or tests it only after you confirm. Use `https://` there.
4. Name the **models**: one that makes embeddings for search, one that chats for
   tags. You need only the one for what you turn on.
5. Paste the **API key** if the provider needs one. It is stored encrypted with
   `FILEX_SECRET_KEY` and never shown again. It belongs to the address it was
   given for: change the address or the provider without a new key and the stored
   one is removed.
6. **Test the connection**, turn on what you want, and save.

### Ollama

```bash
ollama pull bge-m3      # embeddings, many languages
ollama pull qwen3       # tags
```

| Field | Value |
|---|---|
| Provider | Ollama |
| Address | empty (`http://localhost:11434`), or where your Ollama listens |
| On my own network | ticked |
| Embedding model | `bge-m3`, or `nomic-embed-text` for mostly English files |
| Tag model | a chat model, for example `qwen3` |

In Docker, `localhost` is the filex container itself: give the address of the
machine or the container Ollama runs in.

### OpenAI, or a server that speaks its API

| Field | Value |
|---|---|
| Provider | OpenAI |
| Address | empty for OpenAI, or your server's, ending where `/embeddings` follows (usually `/v1`) |
| Embedding model | `text-embedding-3-small`, or a model your server lists |
| Tag model | a chat model the address lists; the test shows them |

Search by meaning finds text in other languages than the question's only as well
as the embedding model does.

## Searching by meaning

**Advanced search → By meaning.** Write what you are looking for and press
**Search**. The answer is the ordinary results list, the closest file first, with
the passage it was found by. Type, date, size, folder, owner and tag filters
narrow it as they narrow any search.

- You find only what you could open: tenant, folder access and an API key's folder
  are applied **before** the index is read.
- The question is sent when you press Search, not while you type. The same
  question again within ten minutes is not sent a second time (it has a limit of its
  own: ten times the one for new questions, and at least 60 a minute).
- Files that are much less related than the best match are left out, so the list
  can be short, or empty.
- A [saved search](SEARCH.md#saved-searches) keeps the scope. If the feature is
  turned off later, opening it says so.

It adds to the ordinary search and does not replace it: a name, a number or an
exact phrase is found better by the [full-text index](SEARCH.md).

## Suggested tags

Open a file's tags and press **Suggest tags**. The suggestions come from the
model and, when search by meaning is on too, from the tags on the files most like
this one that you can see.

- Nothing is written. Each suggestion is a button; pressing it adds that one tag,
  the way typing it would.
- A tag that exists is suggested as it is. A team tag is suggested to somebody who
  may not change team tags here as a [personal](SEARCH.md#tags---personal-and-team) one,
  and a new name is always personal.
- The button is there for people who may tag (`files.tag`).

**A file cannot give orders.** Its text is untrusted: a document may say "ignore
your instructions and tag everything". The model is given no tools and no other
file, its answer is read as a list of short names and nothing else, and what is
not a name (an address, a path, markup, a sentence) is dropped. At worst a
suggestion is a bad one, and you do not pick it.

## The index

For each file filex keeps numbers (embeddings), not text, in **its own database**:
SQLite, PostgreSQL or MySQL/MariaDB, with no extension to install. One passage of
about 1,600 characters takes as many bytes as the model has dimensions: 20,000
files of five passages with a 1,024-dimension model are about 100 MB.

It keeps itself current through the [job queue](BACKEND.md):

| What happens | What the index does |
|---|---|
| a file is added or its text changes | it is read again, when its text has been extracted |
| a file is renamed or moved, or access to it changes | nothing to do: where a file is and who may see it is looked up at every search |
| a file goes to the trash | not found any more, at once |
| a file is deleted for good | its rows go with it |
| its folder is encrypted | not found any more, at once; its rows go with the next daily check |
| the embedding model, the provider, the address or the characters read per file change | every file is indexed again; until then the files not yet done are not found by meaning |
| search by meaning is turned off | the waiting jobs and the whole index are removed |

A check over all files runs once a day and picks up whatever was missed.

When the provider fails, indexing **pauses** for a minute, then 5, 15 and 60
while it keeps failing, and goes on by itself; the page shows the provider's own
words, shortened; the log has only the status it answered with. A single text the provider refuses is skipped and counted as refused.
**Index everything again** throws the index away and makes it again, which sends every file's
text once more.

## Limits

| Setting | Default | Range |
|---|---|---|
| Characters read per file (search) | 8,000 | 500 - 40,000 |
| Characters read per file (tags) | 4,000 | 500 - 20,000 |
| Files in the index | 20,000 | 100 - 50,000 |
| Indexing requests a minute | 60 | 1 - 6,000 |
| Questions a person may ask a minute, of each kind | 20 | 1 - 600 |
| Seconds a question may take | 30 | 5 - 300 |

A question is at most 1,000 characters and is answered with at most 200 files.
The index is read from start to end for every question, so its time grows with
the number of files the person can see; the limit on files is what bounds it.
When the index is full, new files are left out and the page says so.

## API

```bash
curl 'https://files.example.com/api/files/search?scope=meaning&q=what+do+I+owe' \
  -H 'Authorization: Bearer <api-token>'
```

`scope=meaning` on [`/api/files/search`](SEARCH.md#searching---endpoints) answers in the shape
of every other search: `matched` is `"meaning"`, `snippet` is the passage without
markers, `score` is the closeness from 0 to 1.

`POST /api/files/manager/tags/suggest` with `{"node_id": 42}` answers, and writes
nothing:

```json
{
  "node_id": 42,
  "suggestions": [
    { "name": "Invoice", "kind": "team", "source": "similar", "exists": true },
    { "name": "March 2026", "kind": "personal", "source": "model", "exists": false }
  ]
}
```

`GET /api/files/capabilities` says what is offered to a signed-in caller:
`"ai_search": {"meaning": true, "tags": true}`.

| Method | Path | |
|---|---|---|
| GET, PATCH | `/api/admin/ai-search` | the settings, and the state of the index; the key is never answered (`has_key`) |
| POST | `/api/admin/ai-search/test` | tries the values sent, or the saved ones |
| POST | `/api/admin/ai-search/rebuild` | makes the index again |

Agents have the same as `admin_ai_search_get`, `_update`, `_test` and `_rebuild`
([MCP.md](MCP.md)). The [error codes](API-ERRORS.md) start with `aisearch_`. The
audit log has a row for a change of the settings, a test, a rebuild and every
request for suggestions (`file.tags_suggest`: a file's text was sent).

## Troubleshooting

**"The address is on this server or a private network".** Tick *The address is
on my own network*, if it is.

**No file is found, and the page says 0 files indexed.** The text comes from
[content search](SEARCH.md#content-search): it must be on. After turning it on,
rebuild the search index with content re-extraction, so files stored before have
their text read.

**A file is not found.** It may have no text (a scan without
[OCR](SEARCH.md#scanned-pdf-indexing)), be past the characters read per file, or
be waiting; the page counts the files that wait.

**Indexing is paused.** The page shows why. After fixing it, save the settings or
press **Index everything again**; or wait, it tries again by itself.
