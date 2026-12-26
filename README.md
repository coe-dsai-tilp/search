# search

Content search for the MOOC platform of
[coe-dsai-tilp](https://github.com/coe-dsai-tilp). It finds lessons by meaning and by
keyword, down to the page, slide or second of a video. Each person finds only the
lessons they may open.

The service is built, and is in [service/](service/README.md). The indexer and the
language model are not here yet. The plan is in
[pgdb issue 17](https://github.com/coe-dsai-tilp/pgdb/issues/17).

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

## Working here

Same as in `pgdb`: branch from `develop` as `feature/<name>`, open a pull request to
`develop`, and someone else reviews it.

The design is in [commons](https://github.com/coe-dsai-tilp/commons), which is the
authority. Where the two disagree, follow `commons`.

## Licence

See [LICENSE.md](LICENSE.md).
