"""Voice a marked-up chapter with Fish Drama 3, each character in their own fixed voice.

usage: python3 voice.py markup.json voices.json out.wav [server]

voices.json maps a speaker to a voice sample and its transcript:
  {"Рассказчик": {"wav": "bank/m3.wav", "text": "…"}, …, "*": {…}}
"*" voices any speaker not listed. Every part of the chapter gets a reference made of the
samples of the speakers in that part, so a voice stays the same through the book.
server: a llama-server with Drama 3 (default http://127.0.0.1:4700); it needs the GPU.
"""
import base64, io, json, os, sys, urllib.request, wave

CHUNK_CHARS = 900
MAX_VOICES = 5          # a reference holds 30 s: five samples of about 5 s
CHARS_PER_SECOND = 14


def tts(server, text, ref_wav, ref_text, seed):
    body = json.dumps({"input": text, "seed": seed, "n_predict": 3000,
                       "speaker_ref_b64": base64.b64encode(ref_wav).decode(),
                       "speaker_ref_text": ref_text}).encode()
    req = urllib.request.Request(server + "/tts", body, {"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=1800) as r:
        return r.read()


def seconds(data):
    with wave.open(io.BytesIO(data)) as w:
        return w.getnframes() / w.getframerate()


def reference(names, voices):
    """One clip of the speakers' samples in tag order, and its tagged transcript."""
    out, text, params = io.BytesIO(), [], None
    with wave.open(out, "wb") as o:
        for i, name in enumerate(names):
            v = voices.get(name) or voices["*"]
            with wave.open(v["wav"]) as w:
                if params is None:
                    params = w.getparams()
                    o.setparams(params)
                o.writeframes(w.readframes(w.getnframes()))
            o.writeframes(b"\0" * int(params.framerate * 0.3) * params.sampwidth * params.nchannels)
            text.append(f"<|speaker:{i}|>{v['text']}")
    return out.getvalue(), " ".join(text)


def voice_of(name, voices):
    v = voices.get(name) or voices["*"]
    return v["wav"]


def parts_of(segs, voices):
    parts, cur = [], []
    for s in segs:
        if cur:
            size = sum(len(x["text"]) for x in cur) + len(s["text"])
            distinct = {voice_of(x["speaker"], voices) for x in cur + [s]}
            if size > CHUNK_CHARS or len(distinct) > MAX_VOICES:
                parts.append(cur)
                cur = []
        cur.append(s)
    if cur:
        parts.append(cur)
    return parts


def main(markup_path, voices_path, out_path, server="http://127.0.0.1:4700"):
    segs = json.load(open(markup_path))["segments"]
    voices = json.load(open(voices_path))
    base = os.path.dirname(os.path.abspath(voices_path))
    for v in voices.values():
        v["wav"] = os.path.join(base, v["wav"])

    audio = []
    parts = parts_of(segs, voices)
    for n, part in enumerate(parts):
        # speakers that share a voice sample share a tag
        order = []
        for s in part:
            if voice_of(s["speaker"], voices) not in [voice_of(o, voices) for o in order]:
                order.append(s["speaker"])
        tag = {s["speaker"]: next(i for i, o in enumerate(order) if voice_of(o, voices) == voice_of(s["speaker"], voices)) for s in part}
        ref_wav, ref_text = reference(order, voices)
        text = " ".join(f"<|speaker:{tag[s['speaker']]}|>{s['text']}" for s in part)
        expect = sum(len(s["text"]) for s in part) / CHARS_PER_SECOND
        for seed in (1, 2, 3):
            data = tts(server, text, ref_wav, ref_text, seed)
            took = seconds(data)
            if 0.5 * expect <= took <= 2 * expect:
                break
            print(f"part {n}: {took:.0f}s for ~{expect:.0f}s expected, seed {seed}; again", file=sys.stderr)
        audio.append(data)
        print(f"part {n + 1}/{len(parts)}: {took:.0f}s, voices {order}", file=sys.stderr)

    with wave.open(io.BytesIO(audio[0])) as w:
        params = w.getparams()
    pause = b"\0" * int(params.framerate * 0.4) * params.sampwidth * params.nchannels
    with wave.open(out_path, "wb") as out:
        out.setparams(params)
        for data in audio:
            with wave.open(io.BytesIO(data)) as w:
                out.writeframes(w.readframes(w.getnframes()))
            out.writeframes(pause)
    with wave.open(out_path) as w:
        print(f"{out_path}: {w.getnframes() / w.getframerate() / 60:.1f} min", file=sys.stderr)


if __name__ == "__main__":
    main(*sys.argv[1:5])
