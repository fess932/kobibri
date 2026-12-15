# Audiobook: plan

kobibri marks and voices a book's translated chapters in its own queue, shared with
translation. Voicing is off unless switched on for a book. The audio lives in readd
(read.feziv.com); kobibri keeps only temporary files.

## Decided

- **Model:** Fish Drama 3, Q4_K_M, with our own mmproj that has the codec encoder (see the
  README). The owner picked it over VoxCPM2 and Fish S2 Pro on 2026-12-15.
- **Drama 3 only, at every step.** It makes the voice bank, the references and the chapter. No other TTS is
  used, VoxCPM2 included: the owner forbade it.
- **Voices come from a bank made by Drama 3.** Without a reference, Drama reads every speaker tag in one
  random voice, and it takes no description of a voice.
  - A bank voice is a seed whose sample phrase is in the right grammatical gender ("я сам видел" /
    "я сама видела"). A pitch measure checks it: male about 85–155 Hz, female 165–255 Hz.
  - Each character keeps one voice for the whole book (`voices.json`).
  - Each part's reference is made of the samples of the speakers in that part, five at most: a
    reference holds 30 s, so a sample is about 5 s.
- **A book is voiced only after all of it is translated**, in three passes:
  1. Markup over the whole book: who speaks each line, against the book's character registry.
  2. Voices: each character gets one, born from their own line, picked from any chapter.
  3. Voicing, chapter by chapter, with those voices.
  - Chapters added later to an ongoing book reuse the registry. A new character gets a voice the
    same way.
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

- [x] Prototype in `tools/audiobook` (`markup.py`, `voice.py`). Chapter 1 of Florida is voiced, with
      fixed voices: 19 min of audio in 11 min.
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
- [x] **Fixed voices, not a cast per chapter.**
  - Done by hand for chapter 1 (`voices.json`, bank `m*`/`f*`), voiced through Drama's `/tts`.
- [ ] **Automatic voice choice.**
  - Gemma gives each character a profile from the glossary and the text: gender, age, temper,
    importance.
  - Pitch, tempo and pitch spread are measured for each bank voice.
  - Matching rules: gender as a filter; the main characters get the most different voices; minor
    characters share a voice only if they never meet in one scene.
- [ ] **A character's voice is born from their own line.**
  - Gemma picks a line of the character: 60–80 characters (about 5 s), typical of them but not a
    shout, since a reference is copied with its delivery. Grammatical gender in it helps.
  - Drama reads it with 4–6 seeds; the pitch measure drops the wrong gender and voices too close to
    other main characters.
  - The best take stays with the character for the book. A character with no line that long takes a
    bank voice of their gender.
- [ ] **Steady speakers across a book.** Gemma 12B gives the same character different names
      from run to run ("Предок" one time, "мистер" the next). Fix it in the library:
  - keep a speaker registry per book;
  - give the model the closed list of known speakers;
  - let it add a new speaker only as an explicit new entry;
  - check the answer against the list.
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
