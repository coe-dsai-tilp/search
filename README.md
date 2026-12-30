# search

Content search for the MOOC platform of
[coe-dsai-tilp](https://github.com/coe-dsai-tilp). It finds lessons by meaning and by
keyword, down to the page, slide or second of a video. Each person finds only the
lessons they may open.

The service is built, and is in [service/](service/README.md). The indexer reads PDFs,
captions of videos, and texts in a JSON file. The plan is in
[pgdb issue 17](https://github.com/coe-dsai-tilp/pgdb/issues/17).

The version is in [VERSION](VERSION), what changed in [CHANGELOG.md](CHANGELOG.md), and
what is left to do in [HANDOVER.md](HANDOVER.md).

## Layout

| Folder | What goes there |
|--------|-----------------|
| `service/` | `POST /search`. Asks Core what the caller may see, searches, checks the results again, then answers |
| `indexer/` | Copies the settings of the runs from Core, then stores the lessons and their vectors. Runs on its own, not on every search |
| `embed/` | The language model. The service and the indexer must use the same one |

The database is in [pgdb](https://github.com/coe-dsai-tilp/pgdb), under
`src/search/migrations/`. If a change needs both repositories, the `pgdb` pull request
goes in first.

The service and the indexer are separate programs. The service logs in to the search
database as a member of `search_app`, and the indexer as a member of `search_worker`.
They reach Core only through its API, never its database.

## The language model

BGE-M3, run by [Ollama](https://ollama.com). It gives 1024 numbers per text, which is
the size of the column in `pgdb`, and it knows many languages. Its name and version
are in `embed/embed.go`. Pass the same two to `search_by_vector()` and
`search_by_keyword()`: with any other, they find nothing. Embed a question as it is,
with nothing in front.

For the service, that is:

```sh
EMBED_URL=http://127.0.0.1:11434/v1/embeddings
MODEL_ID=bge-m3
MODEL_VERSION=790764642607
MAX_DISTANCE=0.6     # for the sample lessons, see below
```

A search by meaning always finds something, even for a question about nothing in the
lessons. On 24 questions about the 12 sample lessons, the right lesson came first for
20 or 21, at a distance of at most 0.59. For 6 unrelated questions the nearest was at
0.57 or more. So the two overlap, and a limit has to be chosen on real lessons.

## Running the indexer

Needs Go, Ollama, a Core with the demo data of the API, and a search database.

```sh
ollama pull bge-m3
psql -X -f samples/core.sql "$CORE_DATABASE_URL"        # the sample lessons, into Core
export SEARCH_DATABASE_URL=...                          # a member of search_worker
export CORE_URL=http://127.0.0.1:8080                   # the API of Core
export CORE_TOKEN=...                                   # the search token in its SERVICE_TOKENS
go run ./indexer settings
go run ./indexer lessons samples/*.json
```

- `settings` asks Core with `GET /internal/runs/settings`. It can also read a file, for
  example one made with `samples/settings.sql`: `go run ./indexer settings FILE`.
- An item of a lessons file has either `units`, with their text, or a `file` to read them
  from. See "Lessons from files" below.
- Run `settings` again whenever a run changes in Core: suspended, new dates, new
  revision. Until then search has the old settings, which is why the service checks
  with Core.
- `lessons` leaves a revision alone if it is indexed already. `-replace` does it again,
  and search does not find that revision meanwhile.
- Who may find a lesson comes from Core: its flags and its start time, not those in the
  file. The file must be Core's current revision. Lessons that Core has and the file
  does not are named, and search does not find them.
- If it fails halfway, nothing of it is found. The reason is in `search_index.problem`,
  and the next try starts over.
- A title is indexed as a chunk of its own, with the anchor `{}`, because the database
  searches only the text of chunks.
- A text is cut into chunks of whole sentences, at most 180 words each. A chunk repeats
  the last sentences of the one before, up to 30 words. A text with no punctuation, such
  as captions, is cut between words.
- Each sentence of a chunk is also stored alone, with its own vector. It is the snippet
  that search shows. A sentence over 200 characters is stored in parts. This makes
  several times as many texts for the model, so indexing takes longer.

### Lessons from files

```json
{"item_id": "a3f-0b2-07", "title": "Sampling", "kind": "pdf", "file": "week1/sampling.pdf"}
```

- The path is below the folder of the lessons file. A path or a link that leads out of
  it is refused.
- **`.pdf`**: each page becomes one unit, so a match opens the exact page. With the kind
  `slides`, each page is a slide. It needs `pdftotext`, from the package
  `poppler-utils`. Page numbers are left out, and so is a running head or foot after its
  first time, both of which are reported. Pages with no text are named, and so is a damaged file that could be read
  in part. A document with no text at all, such as a scan, is an error, and so is one
  with a page missing: the later pages would have the wrong number.
- **`.vtt` and `.srt`**: the captions of a video, put together into stretches of about 45
  seconds. A match opens the video at the start of its stretch. They must be UTF-8.
- The file itself says nothing about who may read it. As before, that comes from Core.

### Updating from 1.0.0

1. Run the migrations of `pgdb` first, up to `20261228235500_search_passages.sql`. The
   old service goes on working with it. The new service does not start without it.
   The new indexer fails without it, and with `-replace` it has then already deleted
   the index of that revision.
2. Then update the service and the indexer.
3. Index the lessons again with `go run ./indexer lessons -replace FILE...`. Until then
   they are found as before, and their snippet is the start of the chunk.

What it does not do yet:

- Old PDFs made by TeX with bitmap fonts lose ligatures: "first" is read as "rst".
- It does not read scanned pages, videos without captions, or other kinds of files.
- It does not get the files by itself. They must be on the same computer.
- It does not run by itself, and does not delete old revisions.

## Tests

`sh tests/run.sh` starts a PostgreSQL of its own, with the migrations of a `pgdb`
checkout next to this one. It does not need Ollama.

## Working here

Same as in `pgdb`: branch from `develop` as `feature/<name>`, open a pull request to
`develop`, and someone else reviews it.

The design is in [commons](https://github.com/coe-dsai-tilp/commons), which is the
authority. Where the two disagree, follow `commons`.

## Licence

See [LICENSE.md](LICENSE.md).
