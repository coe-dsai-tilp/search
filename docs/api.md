# POST /search

What the search service takes and returns. It follows the rules of
[api.md](https://github.com/coe-dsai-tilp/commons/blob/develop/docs/api.md) in
`commons`. Items marked _(assumed)_ need confirmation.

This searches inside lessons. `POST /courses/search` in the API still finds courses.

## Request

`POST /api/v1/search` _(path assumed)_

```json
{
  "filter": {"q": "why do signals overlap when we sample slowly", "run": "a3f-0b2"},
  "limit": 10
}
```

| Field | Notes |
|-------|-------|
| `filter.q` | The question. Required, 1 to 500 characters _(assumed)_ |
| `filter.run` | Optional. Search in one run only, by its id or short form |
| `limit` | How many lessons to return. 1 to 20, default 10 _(assumed)_ |

Any other field gets `422 validation`.

Someone signed in sends the same `Authorization: Bearer <token>` as to the API. A
visitor sends no token, and finds public lessons only.

## Response

`200`, best result first. One entry per lesson, with up to three places in it
_(assumed)_.

```json
{
  "items": [
    {
      "course": {"id": "…", "short": "intro-signals", "code": "a3f", "title": "Introduction to Signals"},
      "run": {"id": "…", "short": "a3f-0b2", "name": "January 2027"},
      "item_id": "a3f-0b2-07",
      "title": "Sampling theorem",
      "kind": "video",
      "read": {"allowed": true, "via": "gated", "href": "/api/v1/runs/a3f-0b2/items/a3f-0b2-07", "expires_at": null},
      "matches": [
        {"anchor": {"t_start": 870, "t_end": 960}, "snippet": "When the rate is too low, the copies of the spectrum overlap…"}
      ]
    }
  ],
  "next_cursor": null
}
```

- `items` is empty when nothing is found. That is not an error, and it does not say
  that there are lessons the caller may not see.
- Search by meaning can return weak matches, even for a question about nothing in the
  lessons. How close a match must be is a setting, and we choose it later on real
  lessons.
- `course`, `run` and `read` have the shapes of `api.md`. `read` comes from Core, and
  its `href` opens the lesson.
- `anchor` is the place in the lesson, and one of these. It is `null` when the whole
  lesson matched.

  | Kind | Example |
  |------|---------|
  | Pages | `{"page_start": 12, "page_end": 13}` |
  | Slide | `{"slide": 4}` |
  | Sheet | `{"sheet": "Grades", "range": "A1:F40"}` |
  | Video, in seconds | `{"t_start": 870, "t_end": 960}` |

- `snippet` is the sentence of that place that matches best, or a part of it if it is
  long. For a match of the title it is the start of the title. It is plain text of at
  most 200 characters. Show it as text, never as HTML. For lessons that were indexed
  before snippets were sentences, it is the start of the text of that place.
- There are no more pages, so `next_cursor` is always `null` _(assumed)_.
- The response has `Cache-Control: no-store`, because it depends on the caller.

## Errors

Problem details, as in `api.md`.

| `type` | Status | When |
|--------|--------|------|
| `malformed-request` | 400 | The body is not JSON, or is over 16 KB |
| `unauthenticated` | 401 | The token is invalid or expired. It is not treated as a visitor |
| `user-suspended` | 403 | The caller is suspended |
| `onboarding-required`, `email-not-allowed`, `user-erased` | 403, 403, 410 | Core refuses the caller for this reason |
| `unsupported-media-type` | 415 | `Content-Type` is not `application/json` |
| `validation` | 422 | `q` is missing or too long, or a field is not known |
| `rate-limited` | 429 | Too many searches. Carries `Retry-After` |
| `core-unavailable` | 503 | Core did not answer in time. No results, not even public ones. A new type _(assumed)_ |

A `filter.run` that does not exist, or that the caller may not see, gives an empty
list _(assumed)_.

## What happens on each search

1. With a token, ask Core `GET /users/me/permissions` for `content.read_enrolled`,
   `content.read`, `preview.read`, `run.write`, `run.approve` and `run.takedown`.
   A visitor skips this step. The answer is never stored.
2. Call `search_by_vector()` and `search_by_keyword()` with those permissions, and with
   the run if there is a `filter.run`. Each gives the best 100 places, at most three of
   one lesson. Merge the two lists. If a place is in both, show the snippet of the
   keyword search.
3. For each run found, ask Core `GET /runs/{run}` and `GET /runs/{run}/items`, with
   the caller's token, or with none for a visitor. Drop a lesson if the run or the
   lesson is not there, if the revision has changed, or if `read.allowed` is false.
4. If fewer than `limit` lessons are left and there may be more, do steps 2 and 3 once
   more with the best 300 places. Core is not asked again about a run that it has
   answered for in step 3.
5. If Core does not answer in step 1, 3 or 4, return `core-unavailable`.

If the language model does not answer, step 2 searches by keyword only.

Only the indexer needs a credential of its own at the API. It uses it to ask for the
settings of the runs.
