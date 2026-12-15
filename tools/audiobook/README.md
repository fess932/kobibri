# Audiobook (prototype)

Voices a translated chapter with several voices: Gemma marks who speaks each line, Fish Drama 3
reads it through `llama-tts`. These are scripts, run by hand on the model host (192.168.0.100);
nothing in kobibri calls them yet.

## Once: models

Into `~/models/tts`:

- `drama-3-Q4_K_M.gguf` from `ggml-org/drama-3-GGUF`.
- An mmproj **with the codec encoder**, which voice cloning needs. The ggml-org one has none
  ("This model does not support audio input"), so build it with the converter of the same
  llama.cpp version as `llama-tts`:
  - from `fishaudio/drama-3`, download `config.json`, the tokenizer files, `codec.pth` and the
    shards 1, 14 and 15 (the audio tensors and `embed_tokens`);
  - cut `model.safetensors.index.json` down to the tensors of the shards present;
  - run `convert_hf_to_gguf.py <dir> --mmproj --outtype bf16 --outfile mmproj-drama-3-enc-BF16.gguf`.
- `bin.txt`: the directory of the `llama-tts` binary.

## Per chapter

```
python3 markup.py chapter.json glossary.json markup.json
sudo systemctl stop llama-cpp
python3 voice.py markup.json chapter.wav
sudo systemctl start llama-cpp
```

- `chapter.json`: a chapter from the publish page (`chapters/N.json`).
- `glossary.json`: the book's ntranslate glossary; its persons give the cast.

### markup.py

Uses Gemma on `127.0.0.1:1234`, the same one translation uses.

1. Splits each paragraph into narration and lines. The chapter title goes first.
2. Spells numbers in words.
3. Checks every paragraph against the source. If a paragraph's words changed, it stays narration
   as written.
4. Reviews the speakers over the whole chapter.
5. Merges a surname-only speaker into the first name.
6. Re-spells numbers that were left as digits.

### voice.py

Needs the GPU to itself.

1. Makes a cast clip: one line per main voice, at most 30 s.
2. Reads the chapter in parts of about 900 characters. Every part takes the cast clip as its
   voice reference.
3. Joins the parts.

## Measured (2026-12-15, RTX 4080 16 GB)

- `--n-cpu-moe 22` is the most that fits with the encoder mmproj. Speed is about 1.6× real time:
  chapter 1 gave 23.5 min of audio in 15 min.
- Without `-n` the audio stops at about 23 s.
- One generation holds 4096 positions: reference, text and audio together.

## Not done yet

- The cast is made per chapter, so voices change between chapters. The plan is a clip per
  character, kept per book, with each part's reference assembled from its speakers.
