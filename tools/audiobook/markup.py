"""Split a translated chapter into narrator and character lines for a multi-voice TTS.

usage: python3 markup.py chapter.json glossary.json out.json
"""
import difflib, json, re, sys, urllib.request

API = "http://127.0.0.1:1234/v1/chat/completions"
MODEL = "gemma-4-12b-it-q6_k"
NARRATOR = "Рассказчик"
CHUNK = 10

PROMPT = """You prepare a chapter of a Russian novel for an audiobook read by several voice actors.

Characters of this book that appear in the chapter (Russian name — what is known):
{cast}

Split every numbered paragraph below into segments, in order. A segment is either narration
(speaker "{narrator}") or a line spoken or thought by one character (speaker = that character's
Russian name in the nominative, as listed above; for an unnamed one a short role such as
"Король", "Рыцарь", "Голос").

Rules:
- Keep the words and their order. Change only this:
  - drop the dashes that open or interrupt a spoken line; the attribution ("— скомандовал король")
    is narration and becomes its own segment;
  - write every number in Russian words in the right case and gender ("18-й" -> "восемнадцатый",
    "12 рыцарей" -> "двенадцать рыцарей", "S&W SD9" -> "Эс энд Вэ Эс Дэ девять");
  - a word in CAPITALS gets normal case, keep the "!";
  - a sound between asterisks ("*БАХ*", "*ПЛЮХ*") becomes narration "Бах!", "Плюх!";
  - a thought in «» is that character's line, without the «».
- A paragraph of only punctuation (".", "—…") gives no segments.
- Never add or drop words beyond these rules.

Paragraphs:
{paragraphs}

Answer with JSON only: {{"segments": [{{"p": <paragraph number>, "speaker": "<name>", "text": "<text>"}}]}}"""


REVIEW = """Below is a chapter of a Russian novel split into numbered segments, each with the
speaker who voices it in an audiobook. The speakers were assigned ten paragraphs at a time, so
some are wrong. Read the whole chapter and correct them:
- every line of one character carries the same name, the one used most for them (their first
  name, never their surname alone or a form of address like "мистер");
- a message, letter or recording by a character is voiced by that character, not by "{narrator}";
- text shown by a system, a screen or a game interface is "Система";
- narration and attributions ("— сказал он") stay "{narrator}".

Characters known in this book:
{cast}

Segments:
{segments}

Answer with JSON only, listing just the segments whose speaker must change:
{{"changes": [{{"i": <segment number>, "speaker": "<right speaker>"}}]}}"""


def review(segments, cast_text):
    listing = "\n".join(f"[{i}] {s['speaker']}: {s['text']}" for i, s in enumerate(segments))
    prompt = REVIEW.format(narrator=NARRATOR, cast=cast_text, segments=listing)
    for attempt in range(2):
        try:
            changes = ask(prompt, "changes", max_tokens=3000)
        except Exception as e:
            print(f"review: {e}", file=sys.stderr)
            continue
        out = [dict(s) for s in segments]
        for c in changes:
            if isinstance(c, dict) and isinstance(c.get("i"), int) and 0 <= c["i"] < len(out) and str(c.get("speaker", "")).strip():
                out[c["i"]]["speaker"] = c["speaker"].strip()
        print(f"review: {sum(a['speaker'] != b['speaker'] for a, b in zip(segments, out))} speakers changed", file=sys.stderr)
        return out
    return segments


NUMBERS = """Rewrite this Russian text with every number and every unit written out in Russian words,
in the right case and gender ("60 см" -> "шестьдесят сантиметров", "15 человек" -> "пятнадцать
человек"). Change nothing else.

{text}

Answer with JSON only: {{"text": "<the text>"}}"""


def spell_numbers(segments):
    """Numbers the first pass left as digits; the voice model reads digits badly."""
    out = []
    for s in segments:
        if re.search(r"\d", s["text"]):
            try:
                text = ask(NUMBERS.format(text=s["text"]), "text", max_tokens=1000)
                if isinstance(text, str) and not re.search(r"\d", text) and faithful(s["text"], [{"text": text}]):
                    print(f"numbers spelled: {s['text'][:60]} -> {text[:60]}", file=sys.stderr)
                    s = {**s, "text": text}
                else:
                    print(f"numbers left as digits: {s['text'][:70]}", file=sys.stderr)
            except Exception as e:
                print(f"numbers: {e}", file=sys.stderr)
        out.append(s)
    return out


def merge_surnames(segments, text):
    """One character, one speaker: of two names that stand side by side in the text ("Феликс Ариэль",
    "ИИ Джессика"), the rarer speaker joins the more frequent one."""
    count = {}
    for s in segments:
        count[s["speaker"]] = count.get(s["speaker"], 0) + 1
    names = [n for n in count if n != NARRATOR]
    stem = lambda n: re.escape(n[: max(4, len(n) - 2)])
    alias = {}
    for a in names:
        if not a[:1].isupper():
            continue
        for b in names:
            if b != a and b[:1].isupper() and (count[b], b) > (count[a], a) and (
                    re.search(r"\b" + stem(b) + r"\w*\s+" + stem(a), text) or re.search(r"\b" + stem(a) + r"\w*\s+" + stem(b), text)):
                alias[a] = b
    for a in list(alias):
        seen = {a}
        while alias[a] in alias and alias[a] not in seen:
            seen.add(alias[a])
            alias[a] = alias[alias[a]]
    if alias:
        print(f"speakers merged: {alias}", file=sys.stderr)
    out = []
    for s in segments:
        who = alias.get(s["speaker"], s["speaker"])
        if who != NARRATOR and s["text"].startswith(who[: max(4, len(who) - 2)]):
            who = NARRATOR  # "Предок поднял руку…" is about the speaker, not by them
        out.append({**s, "speaker": who})
    return out


def ask(prompt, key="segments", max_tokens=6000):
    body = json.dumps({
        "model": MODEL, "temperature": 0.2, "max_tokens": max_tokens, "response_format": {"type": "json_object"},
        "messages": [{"role": "user", "content": prompt}],
    }).encode()
    req = urllib.request.Request(API, body, {"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=900) as r:
        return json.loads(json.load(r)["choices"][0]["message"]["content"])[key]


def words(s):
    return re.findall(r"[а-яёa-z]+", s.lower())


def faithful(src, segs):
    """The segments keep the source words; numbers may grow into words."""
    a = [w for w in re.findall(r"[а-яёa-z0-9&]+", src.lower()) if not re.search(r"[0-9&]", w)]
    b = words(" ".join(s["text"] for s in segs))
    m = difflib.SequenceMatcher(None, a, b, autojunk=False)
    kept = sum(x.size for x in m.get_matching_blocks())
    budget = 6 * len(re.findall(r"\d+|&", src)) + 2
    return kept >= 0.92 * len(a) and len(b) - kept <= budget


def cast_of(text, glossary):
    out = {}
    for e in glossary["entries"]:
        if e.get("kind") not in ("person", "creature", "nickname"):
            continue
        name = e["ru"]
        if not name[:1].isupper():
            continue
        stem = name[: max(4, len(name) - 2)]
        if re.search(r"\b" + re.escape(stem), text):
            first = name.split()[0]
            out.setdefault(first, " ".join(x for x in (e.get("note", ""), e.get("about", "")) if x))
    return out


def main(chapter_path, glossary_path, out_path):
    doc = json.load(open(chapter_path))
    paras = [doc["name"]] + ["".join(c.get("text", "") for c in p.get("content", [])) for p in doc["doc"]["content"]]
    glossary = json.load(open(glossary_path))
    cast = cast_of("\n".join(paras), glossary)
    cast_text = "\n".join(f"- {n}" + (f" — {a}" if a else "") for n, a in cast.items()) or "- (none)"

    result, fallbacks = [], 0
    for start in range(0, len(paras), CHUNK):
        part = {i: p for i, p in enumerate(paras[start:start + CHUNK], start) if re.search(r"\w", p)}
        prompt = PROMPT.format(cast=cast_text, narrator=NARRATOR,
                               paragraphs="\n".join(f"[{i}] {p}" for i, p in part.items()))
        segs = []
        for attempt in range(2):
            try:
                segs = ask(prompt)
                break
            except Exception as e:
                print(f"chunk {start}: {e}", file=sys.stderr)
        by_p = {}
        for s in segs:
            if isinstance(s, dict) and s.get("text", "").strip() and s.get("p") in part:
                by_p.setdefault(s["p"], []).append({"speaker": s.get("speaker") or NARRATOR, "text": s["text"].strip()})
        for i, p in part.items():
            got = by_p.get(i, [])
            if not got or not faithful(p, got):
                fallbacks += 1
                print(f"paragraph {i}: kept as narration: {p[:70]}", file=sys.stderr)
                got = [{"speaker": NARRATOR, "text": p}]
            for s in got:
                result.append({"p": i, **s})
        print(f"paragraphs {start}-{start + CHUNK - 1} done", file=sys.stderr)

    json.dump(result, open(out_path + ".first.json", "w"), ensure_ascii=False, indent=1)
    result = spell_numbers(merge_surnames(review(result, cast_text), "\n".join(paras)))
    json.dump({"name": doc["name"], "cast": cast, "segments": result, "fallbacks": fallbacks},
              open(out_path, "w"), ensure_ascii=False, indent=1)
    lines = {}
    for s in result:
        lines[s["speaker"]] = lines.get(s["speaker"], 0) + 1
    print(f"{len(result)} segments, {fallbacks} paragraphs kept as narration, speakers: {lines}", file=sys.stderr)


def review_only(markup_path):
    m = json.load(open(markup_path))
    cast_text = "\n".join(f"- {n}" + (f" — {a}" if a else "") for n, a in m["cast"].items())
    paras = ["".join(c.get("text", "") for c in p.get("content", [])) for p in json.load(open(sys.argv[3]))["doc"]["content"]]
    m["segments"] = merge_surnames(m["segments"], "\n".join(paras))
    json.dump(m, open(markup_path, "w"), ensure_ascii=False, indent=1)


if __name__ == "__main__":
    if sys.argv[1] == "--review":
        review_only(sys.argv[2])
    else:
        main(*sys.argv[1:4])
