# Changelog

All notable changes to this repository. The format is
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the versions follow
[Semantic Versioning](https://semver.org/). The newest version is first.

## [1.0.0] - 2026-12-27

First version. Search inside lessons, by meaning and by keyword, where each person
finds only the lessons they may open. It works on sample lessons, and does not read
real PDFs or videos yet.

It needs the search database of `pgdb` 1.0.0 or later, and an API with the credential
of search and `GET /internal/runs/settings` (api pull request 5).

### Added

- The service, `POST /api/v1/search`. It asks Core what the caller may do on every
  search, and asks again about each lesson before showing it. If Core does not answer,
  nothing is shown. If the language model does not answer, it searches by keyword only.
- The indexer. `settings` copies the access settings of the Runs from Core, and
  `lessons` stores the lessons and their vectors. Who may find a lesson comes from
  Core, not from the lesson files.
- BGE-M3, run by Ollama, as the language model of both.
- A limit on searches a minute for each address.
- Sample lessons for three Runs, 12 in all.
- `docs/api.md`, on what `POST /search` takes and returns.

[1.0.0]: https://github.com/coe-dsai-tilp/search/releases/tag/v1.0.0
