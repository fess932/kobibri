---
name: kobibri
description: Working on kobibri, a Calibre → Kobo sync server with web-novel import and translation. Use for ANY task in this repository - before writing code, when behaviour changes, when something new is learned about the Kobo protocol, and when touching the deployment or the translation model. Triggers - kobo, calibre, sync, entitlement, kepub, metadata.db, sync point, tombstone, reading state, import, translation, glossary.
---

# kobibri

A Calibre → Kobo sync server. **A sync is reconciliation between immutable snapshots, not a
delta over timestamps.**

`docs/NOTES.md` is the only document: design, protocol, invariants, style, open items. Read
the relevant part before writing code. The LANDMINE list in it describes behaviour that breaks
a device silently rather than failing. Do not reconstruct it from memory.

## Rules

- **No comments in Go** (owner, 2026-08-23). The why goes in `docs/NOTES.md`. The one
  exception is a line that looks wrong because of a firmware quirk: one line pointing at the
  landmine.
- Standard library first. A new dependency has to earn its place.
- Every landmine gets a test: golden JSON for wire shapes, the fake device for scenarios.
- An applied migration is never edited. Add `internal/store/migrations/NNNN_<name>.sql`
  (four digits, next number).
- A new route goes into `internal/kobo/openapi.json`, or the coverage test fails.
- Edit Go declarations directly. Scripted whitespace-sensitive edits fail silently after
  `gofmt` realigns fields.
- A background server started in one shell call does not survive into the next.

## Own libraries

`github.com/fess932/novelkit` (reader-site downloads) and `github.com/fess932/ntranslate`
(translation with a local model, kept apart on purpose). Both are the owner's, both default
branch `master`.

- At the start of any work, compare `gh api repos/fess932/<lib>/tags` with `go.mod`. If a newer
  tag exists: `go get <lib>@<tag>`, `go mod tidy`, `make check`, commit, push, without asking.
  Prefer a tag to a pseudo-version.
- A change to a library is made in its own repository (`~/git/<lib>`), tested, committed,
  tagged and pushed there first. Then kobibri moves to the tag.

## Writing to NOTES.md

Only what is **true now and not derivable from the code**: a protocol fact measured on
hardware, a decision whose reasoning would otherwise be lost, an invariant, a considered no.

- A landmine: one bullet in the LANDMINE list, with what was measured and on what.
- A change that contradicts a line: fix that line in place. Never append a correction beside it.
- Anything else worth keeping: one or two lines at the end of `## Log`.

Not a journal. Short sentences, the non-obvious why, no preamble.

## Deployment

- **Server:** `192.168.0.200` (Fedora, podman-compose), `/srv/composes/kobibri/compose.yml`,
  data in `./data`. Image `ghcr.io/fess932/kobibri:latest`, built by CI on every push to
  `main` after the tests pass. To roll out:
  `cd /srv/composes/kobibri && sudo podman-compose pull kobibri && sudo podman-compose up -d --force-recreate --no-deps kobibri`.
  The stack runs under root podman: without sudo, podman-compose builds a second rootless
  copy that fails on the port. Without `--force-recreate` a new image is not picked up.
- **Translation model:** `192.168.0.100` (NixOS, RTX 4080). It runs llama.cpp on CUDA in
  router mode as `services.llama-cpp`, declared in `~/nixos-config/modules/nixos/llm.nix` on
  that host. Models are INI preset sections, and a section name is the model id. A model
  loads on the first request that names it (about 2 s), one at a time, and unloads after 10
  minutes idle. `/v1/models` lists it even when unloaded. It serves kobibri as
  `gemma-4-12b-it-q6_k` on `:1234/v1`. Apply changes with `make switch` there; it needs sudo,
  so the owner runs it.
- `KOBIBRI_TRANSLATE_URL` keeps both .42 (LM Studio) and .100. The unique model name is what
  picks the host: kobibri uses an address only if `/v1/models` lists that exact name, so the
  LM Studio `gemma-4-12b-it` (a weaker quantisation) is skipped (owner, 2026-12-15).
- A finished translation is never redone on its own: reading positions point into it. Source
  cleanup (novelkit) applies to chapters translated from then on. Better prompts or glossary
  checks reach old chapters only when the owner deliberately translates a book again.
- Per-book glossaries: `data/imports/translations/<site>/<book>/glossary.json`.

## Commands

```
make check    # go vet + go test, what CI runs
make lint     # golangci-lint stock set, no config file, keep it at zero; not in CI
make race     # not in CI; run after touching the scanner, scheduler or sync engine
make dev      # serve on the LAN with the full wire trace in dev.log
make run DATA=./data BASE_URL=http://192.168.1.10:8078
make migrate
```
