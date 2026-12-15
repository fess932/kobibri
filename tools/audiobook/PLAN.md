# Audiobook: plan

kobibri marks and voices a book's translated chapters in its own queue, shared with
translation. Voicing is off unless switched on for a book. The audio lives in readd
(read.feziv.com); kobibri keeps only temporary files.

## Decided

- **Model:** Fish Drama 3, Q4_K_M, with our own mmproj that has the codec encoder (see the
  README). The owner picked it over VoxCPM2 and Fish S2 Pro on 2026-12-15.
- **Drama 3 only, at every step.** It makes the voice bank, the references and the chapter. No other TTS is
  used, VoxCPM2 included: the owner forbade it.
- **One good voice for the whole book.** The owner chose it on 2026-12-15 after hearing both: a
  single voice Drama made itself (chapter 1, v1) sounded better than characters cloned from short
  generated samples, which came out uneven.
  - The book's voice is one reference clip of about 25 s that Drama generated with no reference,
    its transcript tagged `<|speaker:0..3|>`; Drama reads every tag in that one voice.
  - The narrator is tag 0; the characters of each part take tags 1–3 in turn, so a tag changes the
    delivery at a turn of dialogue, never the voice. A tag missing from the reference gets a
    random voice: that is why the king sounded female in v1.
  - Choosing the book's voice: a few Drama takes with different seeds, the owner picks one by ear.
  - Parked, not dropped: a voice per character (bank by seed, pitch check for gender, a voice born
    from the character's own line). Kept in `cast.py` and `voices.json` mode of `voice.py`.
- **A book is voiced only after all of it is translated:** markup over the whole book in order
  (each chapter sees the story so far and the end of the one before), then voicing.
- **Markup:** done by the LLM that already translates (Gemma 4 12B). It splits narration from
  lines, names the speaker and spells numbers.
- **One GPU, one model at a time.** llama-server already runs as a router with `--models-max 1`.
  A `/tts` request for Drama 3 unloads Gemma and loads Drama 3, and the reverse happens on the
  next translation request. kobibri never stops the service.
  - Translation and voicing go through the same queue in kobibri: one job at a time, the same
    mutex `translateNext` holds now.
- **Off by default:** a per-book switch. Without it the queue never voices.
- **A library apart from kobibri,** as ntranslate is for translation. Its working name is
  `nvoice`. It holds markup, cast, voicing and the `/tts` client. kobibri only schedules and
  stores.

## How it fits

```
kobibri queue (one job at a time)
  translate chapter N   -> llama-server: Gemma
  voice chapter N       -> nvoice: markup (Gemma) -> parts -> llama-server /tts (Drama 3)
                        -> chapter-N.opus (temporary, in kobibri's data dir)
                        -> push to readd -> delete the temporary file
```

**readd** (`~/git/readd`, Rust/Axum, read.feziv.com):

- It is the library of record: player, progress, storage.
- It takes mp3, m4a, ogg, opus, flac and wav.
- Books arrive through an upload:
  `POST /api/books/uploads` -> `PUT …/files/{i}?offset=` -> `POST …/finish {title, author, files}`.
- **kobibri pushes.** It knows when a chapter is done, and readd needs no poller and no access
  to kobibri.

## Steps

- [x] Prototype in `tools/audiobook` (`markup.py`, `voice.py`). Chapter 1 of Florida is voiced:
      about 19 min of audio in 11 min.
- [ ] **nixos-config:** a Drama 3 preset in the llama-server models file.
  - Contents: model, our mmproj, `n-cpu-moe 22`, `ctx-size 4096`.
  - The model files go to a fixed path. The mmproj is not downloadable, so it is built once and
    kept there.
  - Check that `/tts` works through the router and that it swaps Gemma and Drama 3.
  - Measure how long one swap takes.
- [ ] **nvoice library (Go):**
  - port `markup.py` and `voice.py`;
  - replace `llama-tts` subprocesses with the `/tts` endpoint (`speaker_ref_b64`,
    `speaker_ref_text`, `seed`, `n_predict`);
  - join the parts and encode them to opus;
  - tests against a fake server.
- [x] **One voice for the book** (`voice.py voice.wav`): the v1 clip, tags 0–3 in turn.
- [ ] **Choosing the book's voice in kobibri** (tried by hand on Florida 2026-12-15; the owner
      wants it in the app):
  - Sample text: the first four sentences of the book's annotation (`Description` in the import
    job), one per tag `<|speaker:0..3|>`, about 25 s. Every tag the chapters use is then in the
    reference, all in one voice, and the delivery fits the book.
  - Drama reads it with no reference, seeds 1–6: six candidates, each its own voice.
  - The book page plays them; the owner picks one. No pick: the first male one by pitch.
  - The pick is generated again with the same seed and no length cap (a capped take is cut, and
    its transcript would not match), checked to be under 30 s, and kept with the book as its voice.
  - "Other voices" makes six more seeds.
- [x] **Markup without a model for speakers** (the default): code tells narration from lines by
      Russian dialogue typography, lines of neighbouring paragraphs alternate two tags, Gemma
      only spells out numbers (one request per chapter). Chapter 1: 70 s, against 16 min when
      Gemma rewrote the whole text. Naming speakers stays behind `registry.json`.
- [x] **Markup quality is measured:** `eval.py` against `gold/` (who speaks each line, no book
      text). With one voice a wrong speaker costs little, but dialogue turns and numbers still
      matter.
- [x] **Context like ntranslate:** the story so far and the end of the previous chapter.
- [x] **Character registry** (`registry.py`), built over the whole book from the glossary; markup
      takes speakers from it.
- [ ] *Parked:* a voice per character (`cast.py`, bank, pitch check).
- [ ] **kobibri:**
  - a per-book switch, off by default;
  - a "voice chapter" job in the shared queue, behind translation;
  - status on the import page;
  - temporary files under the data dir.
- [ ] **readd:**
  - an API to add chapters to an existing book (today an upload only creates a new book);
  - a token for kobibri.
- [ ] **kobibri pushes** each voiced chapter to readd and deletes the local copy once readd has
      it.

## Open questions

- readd has its own `tts-jobs`: epub voicing through `TTS_SERVER_URL`, still in development.
  Keep them, or let kobibri's voicing replace them?
