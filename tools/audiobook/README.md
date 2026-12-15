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
llama-server -m drama-3-Q4_K_M.gguf -mm mmproj-drama-3-enc-BF16.gguf -ngl 99 --n-cpu-moe 26 -c 4096 --port 4700 &
python3 voice.py markup.json voices.json chapter.wav
kill %1; sudo systemctl start llama-cpp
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

1. `voices.json` maps each speaker to a sample from the Drama voice bank and that sample's text.
2. Reads the chapter through `/tts` in parts of about 900 characters, with three voices at most per
   part.
3. Every part's reference is the samples of its own speakers.
4. Joins the parts.

## Measured (2026-12-15, RTX 4080 16 GB)

- `llama-tts` fits `--n-cpu-moe 22` with the encoder mmproj. `llama-server` needs 26.
- Chapter 1 gave 19 min of audio in 11 min.
- Without `-n` the audio stops at about 23 s.
- One generation holds 4096 positions: reference, text and audio together.

See PLAN.md for what is not done yet.
