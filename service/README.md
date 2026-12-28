# Search service

Answers `POST /api/v1/search`, as [docs/api.md](../docs/api.md) says. Written in Go,
like the API.

On each search it asks Core what the caller may do, searches the search database by
meaning and by keyword, and then asks Core about each lesson found. If Core does not
answer, nothing is shown.

It needs the migrations of `pgdb` up to `20261228235500_search_passages.sql`, and does not
start without them.

## Settings

| Name | Needed | Notes |
|------|--------|-------|
| `DATABASE_URL` | yes | The search database. The login is a member of `search_app` and nothing else |
| `CORE_URL` | yes | The API, without `/api/v1`, for example `http://api:8080` |
| `EMBED_URL` | yes | The full address of the embeddings call of the language model, for example `http://model:8080/v1/embeddings` |
| `EMBED_KEY` | no | Sent to the model as a bearer token |
| `MODEL_ID`, `MODEL_VERSION` | yes | Exactly what the indexer wrote in `search_index`. If they differ, nothing is found |
| `MAX_DISTANCE` | no | Drop results by meaning that are further than this, from 0 to 2. Default 1. Set it once the model is chosen, or a nonsense question still finds something |
| `SEARCH_RATE_LIMIT` | no | Searches a minute for each address. Default 60, and 0 turns it off |
| `CLIENT_IP_HEADER` | no | The header in which the proxy gives the address, for example `CF-Connecting-IP`. Set it behind a proxy, or all callers share one limit |
| `CORE_TIMEOUT` | no | Default `3s` |
| `EMBED_TIMEOUT` | no | Default `10s`. Ollama unloads an idle model, and loading it takes a few seconds. If the service gives up first, the loading stops too, and search stays on keywords only |
| `ADDR` | no | Default `:8090` |

The model must offer the embeddings call of OpenAI (`{"model", "input"}`), and give
1024 numbers. If it does not answer, search goes on by keyword only and logs a warning.

`/api/v1/search` must be on the same host as the API, so that the links to the lessons
work. Send that one path to this service in the proxy.

## Try it

```sh
docker build -t search-service service
```

The image also holds `/standin`, which takes the place of the language model on your own
computer. It only counts words, so it cannot find by meaning. Never use it for real.

## Test

The tests need an empty search database, made with the migrations in `pgdb`. **They
delete everything in it.**

```sh
export TEST_ADMIN_URL="postgres://postgres:...@localhost/search_test?sslmode=disable"
export TEST_DATABASE_URL="postgres://a_member_of_search_app:...@localhost/search_test?sslmode=disable"
go test -race ./...
```

Without these two, only the tests that need no database run.

## Known limits

- It looks at the best 100 places by meaning and by keyword, and once more at the best
  300 if too few lessons are left after the check with Core. If Core drops nearly all of
  those too, the answer is short, although there may be more. Run `indexer settings`
  often, so that few are dropped.
- Over all runs, the search by meaning uses an index that is not exact, and can miss a
  place. With `filter.run` it compares every place of that run.
- Lessons that were indexed before the passages came show the start of the chunk as their
  snippet. Index them again with `indexer lessons -replace`.
- The limit on searches is counted in each copy of the service, not across them.
