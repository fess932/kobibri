"""Voice a marked-up chapter with Fish Drama 3 through llama-tts, one steady voice per speaker.

usage: python3 voice.py markup.json out.wav
Needs the GPU to itself: stop llama-cpp first.
"""
import json, os, subprocess, sys, wave

TTS = os.path.join(open(os.path.expanduser("~/models/tts/bin.txt")).read().strip(), "llama-tts")
MODEL = os.path.expanduser("~/models/tts/drama-3-Q4_K_M.gguf")
MMPROJ = os.path.expanduser("~/models/tts/mmproj-drama-3-enc-BF16.gguf")
NARRATOR = "Рассказчик"
CHUNK_CHARS = 900
CAST_VOICES = 6
CHARS_PER_SECOND = 14


def run(text, out, seed, ref=None):
    with open(out + ".txt", "w") as f:
        f.write(text)
    cmd = [TTS, "-m", MODEL, "-mm", MMPROJ, "-ngl", "99", "--n-cpu-moe", "22", "-c", "4096",
           "-n", "3000", "--seed", str(seed), "-f", out + ".txt", "--output", out]
    if ref:
        cmd += ["--tts-speaker-file", ref[0], "--tts-speaker-text", ref[1]]
    with open(out + ".log", "w") as log:
        code = subprocess.run(cmd, stdout=log, stderr=log).returncode
    if code or not os.path.exists(out):
        raise RuntimeError(f"llama-tts failed ({code}), see {out}.log")
    return seconds(out)


def seconds(path):
    with wave.open(path) as w:
        return w.getnframes() / w.getframerate()


def tagged(segs, ids):
    return " ".join(f"<|speaker:{ids[s['speaker']]}|>{s['text']}" for s in segs)


def main(markup_path, out_path):
    m = json.load(open(markup_path))
    segs = m["segments"]
    work = os.path.splitext(out_path)[0] + "-parts"
    os.makedirs(work, exist_ok=True)

    count = {}
    for s in segs:
        count[s["speaker"]] = count.get(s["speaker"], 0) + 1
    order = [NARRATOR] + sorted((k for k in count if k != NARRATOR), key=lambda k: -count[k])
    ids = {name: min(i, 15) for i, name in enumerate(order)}
    print("voices:", {n: ids[n] for n in order}, file=sys.stderr)

    # casting: one line per main voice, the clip every part is cloned from (llama-tts keeps 30 s of it)
    cast = []
    for name in order[:CAST_VOICES]:
        lines = sorted((s for s in segs if s["speaker"] == name and len(s["text"]) >= 15),
                       key=lambda s: abs(len(s["text"]) - 45))
        if lines and sum(len(c["text"]) for c in cast) + len(lines[0]["text"]) <= 330:
            cast.append({"speaker": name, "text": lines[0]["text"]})
    cast_wav = os.path.join(work, "cast.wav")
    while True:
        took = run(tagged(cast, ids), cast_wav, seed=1)
        if took <= 29.5 or len(cast) <= 2:
            break
        cast.pop()
    ref = (cast_wav, tagged(cast, ids))
    print(f"cast: {len(cast)} voices, {took:.1f}s", file=sys.stderr)

    chunks, cur = [], []
    for s in segs:
        if cur and sum(len(x["text"]) for x in cur) + len(s["text"]) > CHUNK_CHARS:
            chunks.append(cur)
            cur = []
        cur.append(s)
    if cur:
        chunks.append(cur)

    parts = []
    for i, chunk in enumerate(chunks):
        expect = sum(len(s["text"]) for s in chunk) / CHARS_PER_SECOND
        out = os.path.join(work, f"part{i:03d}.wav")
        for seed in (1, 2, 3):
            took = run(tagged(chunk, ids), out, seed, ref)
            if 0.5 * expect <= took <= 2 * expect:
                break
            print(f"part {i}: {took:.0f}s for ~{expect:.0f}s expected, seed {seed}; again", file=sys.stderr)
        parts.append(out)
        print(f"part {i + 1}/{len(chunks)}: {took:.0f}s", file=sys.stderr)

    with wave.open(parts[0]) as w:
        params = w.getparams()
    pause = b"\0" * int(params.framerate * 0.4) * params.sampwidth * params.nchannels
    with wave.open(out_path, "wb") as out:
        out.setparams(params)
        for p in parts:
            with wave.open(p) as w:
                out.writeframes(w.readframes(w.getnframes()))
            out.writeframes(pause)
    print(f"{out_path}: {seconds(out_path) / 60:.1f} min", file=sys.stderr)


if __name__ == "__main__":
    main(*sys.argv[1:3])
