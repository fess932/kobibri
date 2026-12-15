"""Give each speaker of a chapter a voice born from their own line, through Drama 3.

usage: python3 cast.py markup.json genders.json outdir [server]

genders.json: {"Феликс": "m", "ИИ": "f", …}; a speaker not in it is taken as male.
For each speaker, most frequent first, one line of about 5 s is read with several seeds.
A take of the wrong gender by pitch is dropped; of the rest, the one farthest in pitch from
the voices already chosen is kept. A speaker with no line long enough gets a take of a stock
phrase in their gender. Writes outdir/<n>.wav and outdir/voices.json for voice.py.
"""
import json, os, sys, wave, io
import numpy as np
from voice import tts_plain, seconds

SEEDS = (1, 2, 3, 4, 5)
STOCK = {"m": "Я сам всё видел и сразу понял, что это был он.",
         "f": "Я сама всё видела и сразу поняла, что это была она."}


def pitch(data):
    with wave.open(io.BytesIO(data)) as w:
        sr = w.getframerate()
        x = np.frombuffer(w.readframes(w.getnframes()), dtype=np.int16).astype(np.float32)
        if w.getnchannels() > 1:
            x = x.reshape(-1, w.getnchannels()).mean(1)
    x /= 32768
    n, hop, lo, hi, out = int(sr * 0.04), int(sr * 0.01), int(sr / 400), int(sr / 70), []
    for i in range(0, len(x) - n, hop):
        fr = x[i:i + n] * np.hanning(n)
        if np.sqrt((fr ** 2).mean()) < 0.02:
            continue
        ac = np.correlate(fr, fr, "full")[n - 1:]
        if ac[0] <= 0:
            continue
        k = lo + np.argmax(ac[lo:hi])
        if ac[k] / ac[0] > 0.5:
            out.append(sr / k)
    return float(np.median(out)) if out else 0.0


def gender_of(hz):
    return "m" if 0 < hz < 160 else "f" if hz >= 160 else "?"


def line_of(segs, speaker):
    """A line of about 5 s: 45–100 letters, the fewest exclamations, closest to 70."""
    lines = [s["text"] for s in segs if s["speaker"] == speaker and 45 <= len(s["text"]) <= 100]
    return min(lines, key=lambda t: (t.count("!"), abs(len(t) - 70)), default=None)


def main(markup_path, genders_path, outdir, server="http://127.0.0.1:4700"):
    segs = json.load(open(markup_path))["segments"]
    genders = json.load(open(genders_path))
    os.makedirs(outdir, exist_ok=True)
    count = {}
    for s in segs:
        count[s["speaker"]] = count.get(s["speaker"], 0) + 1
    chosen, voices = [], {}
    for n, speaker in enumerate(sorted(count, key=lambda k: -count[k])):
        want = genders.get(speaker, "m")
        line = line_of(segs, speaker)
        if line:
            # a shout raises a man's pitch past the gender line and stays in the voice; the sample is calm
            line = line.replace("!", ".").replace("?.", "?")
        # a line with no grammatical gender often comes out female; the stock phrase steers it
        tries = [line, f"{STOCK[want]} {line}"] if line else [STOCK[want]]
        takes = []
        for text in tries:
            for seed in SEEDS:
                data = tts_plain(server, text, seed)
                hz, dur = pitch(data), seconds(data)
                ok = gender_of(hz) == want and 2.5 <= dur <= 11
                print(f"{speaker} seed {seed}: {hz:.0f} Hz {dur:.1f}s {'ok' if ok else 'no'}", file=sys.stderr)
                if ok:
                    takes.append((hz, data))
            if takes:
                break
        if not takes:
            print(f"{speaker}: no take of gender {want}; left to the default voice", file=sys.stderr)
            continue
        hz, data = max(takes, key=lambda t: min((abs(t[0] - c) for c in chosen), default=0))
        chosen.append(hz)
        path = os.path.join(outdir, f"{n}.wav")
        open(path, "wb").write(data)
        voices[speaker] = {"wav": f"{n}.wav", "text": text}
        print(f"→ {speaker}: {hz:.0f} Hz «{text}»", file=sys.stderr)
    voices["*"] = voices[max(count, key=lambda k: count[k])]
    json.dump(voices, open(os.path.join(outdir, "voices.json"), "w"), ensure_ascii=False, indent=1)


if __name__ == "__main__":
    main(*sys.argv[1:5])
