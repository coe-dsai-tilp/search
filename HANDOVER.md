# Handover

For the next person. Read [README.md](README.md) first, then
[docs/api.md](docs/api.md) and [service/README.md](service/README.md).

## Where it stands

The service and the indexer are built, and work with 12 sample lessons. The whole of
it ran on one computer, with Core, `rbac`, the UI and the real model. It has not run on
AWS, and speed was not measured on real lessons.

## Rules (keep them)

- Use git flow. Work on `feature/<name>`, and open a pull request into `develop`.
  Someone else reviews it.
- `commons` is the authority on the design. The database is in `pgdb`. If a change
  needs both repositories, the `pgdb` pull request goes in first.
- Reach Core only through its API, never its database.
- Keep the second check with Core, about each lesson found. The settings in the search
  database are a copy and can be old, so this check is what keeps back a Run that was
  suspended a minute ago.
- The service and the indexer must use the same model and version. With another one
  nothing is found, and every lesson has to be indexed again.
- A missing answer or a missing flag means that nothing is shown or stored.

## Pending

- Read videos without captions, and scanned pages. PDFs with text and captions work.
- Get the files of a published revision by itself, instead of from a folder
  ([api issue 26](https://github.com/coe-dsai-tilp/api/issues/26)).
- Run the indexer by itself. Today someone runs `settings` and `lessons` by hand when a
  Run changes in Core.
- Delete old revisions from the search database.
- Index the lessons again that were indexed with 1.0.0, with `lessons -replace`. Until
  then their snippets are the start of the chunk, not the sentence that matches. The
  order of the update is in [README.md](README.md).
- Keep a revision searchable while it is indexed again with `-replace`.

## Open decisions

1. `MAX_DISTANCE`, how close a match must be. 0.6 fits the sample lessons. Choose it
   again on real ones.
2. The model. BGE-M3 is the choice for the demo. One with a size other than 1024 needs a
   new migration in `pgdb`.
3. How old the copy of the settings may be before search stops using it.

## On a server

- Send `/api/v1/search` to the service, on the same host as the API.
- Set `CLIENT_IP_HEADER`, or everyone shares one limit of 60 searches a minute.
- Set `OLLAMA_KEEP_ALIVE=-1` for Ollama, so that the model stays loaded.
- Run all migrations of `pgdb` before the API and the service start.

## First steps

1. `git pull` on `develop`, with a checkout of `pgdb` next to this one.
2. `sh tests/run.sh`.
