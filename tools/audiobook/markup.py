"""Split a translated chapter into narrator and character lines for a multi-voice TTS.

usage: python3 markup.py chapter.json registry.json out.json [previous-markup.json]

registry.json is the book's character registry made by registry.py.

previous-markup.json is the markup of the chapter before: its end and the story so far are
shown to the model, as ntranslate does for translation.
"""
import difflib, json, re, sys, urllib.request

API = "http://127.0.0.1:1234/v1/chat/completions"
MODEL = "gemma-4-12b-it-q6_k"
NARRATOR = "Рассказчик"
CHUNK = 10
BEFORE = 8          # segments shown from before the paragraphs being marked up
STORY = 3           # summaries of previous chapters kept

PROMPT = """You prepare a chapter of a Russian novel for an audiobook read by several voice actors.

Characters of this book who may speak here (name, gender, who they are, other names the text uses):
{cast}

The story so far:
{story}

What comes right before these paragraphs, already split, with its speakers:
{before}

Split every numbered paragraph below into segments, in order. A segment is either narration
(speaker "{narrator}") or a line spoken or thought by one character. The speaker is the
character's name exactly as listed above, even when the text calls them by another of their names.
Only a character missing from the list gets a short role such as "Король", "Рыцарь", "Торговец".
An AI or assistant that talks through a system screen is that character; "Система" is only an
impersonal notification.
A dialogue often goes on from what comes before: keep the same speakers unless the text says otherwise.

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
- the speaker is a name exactly as listed below, never another name of that character;
- a message, letter or recording by a character is voiced by that character, not by "{narrator}";
- an AI or assistant that talks through a system screen is that character; only an impersonal
  notification is "Система";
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


def stem_re(name):
    return r"\b" + r"\s+".join(re.escape(w[: max(4, len(w) - 2)]) + r"\w*" for w in name.split())


def cast_of(text, chars, earlier):
    """The characters named in the chapter, those who spoke just before, and the three most mentioned."""
    top = sorted(chars, key=lambda c: -c.get("mentions", 0))[:3]
    return [c for c in chars if c in top or c["name"] in earlier
            or any(re.search(stem_re(n), text) for n in [c["name"]] + c["aliases"])]


def cast_text_of(cast):
    g = {"m": "м", "f": "ж"}
    return "\n".join(f"- {c['name']} ({g.get(c['gender'], '?')}) — {c['about']}"
                     + (f"; также: {', '.join(c['aliases'])}" if c["aliases"] else "") for c in cast) or "- (none)"


def to_registry(segments, chars):
    """A speaker named by another of a character's names becomes that character; a segment that
    opens with its speaker's name is about them, so it is narration."""
    names = {n.lower(): c["name"] for c in chars for n in [c["name"]] + c["aliases"]}
    def canon(speaker):
        if speaker.lower() in names:
            return names[speaker.lower()]
        for n, c in names.items():
            if len(n) >= 4 and re.search(r"\b" + re.escape(n) + r"\b", speaker.lower()):
                return c
        return speaker
    out = []
    for s in segments:
        who = canon(s["speaker"])
        if who != NARRATOR and re.match(stem_re(who), s["text"]):
            who = NARRATOR  # "Предок поднял руку…" is about the speaker, not by them
        out.append({**s, "speaker": who})
    return out


def main(chapter_path, registry_path, out_path, previous_path=None):
    doc = json.load(open(chapter_path))
    if "doc" in doc:  # a chapter from the publish page
        paras = [doc["name"]] + ["".join(c.get("text", "") for c in p.get("content", [])) for p in doc["doc"]["content"]]
    else:  # a chapter from the import job
        paras = [doc["name"]] + doc["paragraphs"]
    chars = json.load(open(registry_path))["characters"]
    previous = json.load(open(previous_path)) if previous_path else {"segments": [], "story": []}
    cast = cast_of("\n".join(paras), chars, {s["speaker"] for s in previous["segments"][-BEFORE:]})
    cast_text = cast_text_of(cast)
    story = "\n".join(f"- {x}" for x in previous.get("story", [])[-STORY:]) or "- (the book begins here)"

    result, fallbacks = [], 0
    for start in range(0, len(paras), CHUNK):
        part = {i: p for i, p in enumerate(paras[start:start + CHUNK], start) if re.search(r"\w", p)}
        before = "\n".join(f"{s['speaker']}: {s['text']}" for s in (previous["segments"] + result)[-BEFORE:]) or "(nothing)"
        prompt = PROMPT.format(cast=cast_text, narrator=NARRATOR, story=story, before=before,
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
    result = spell_numbers(to_registry(review(to_registry(result, chars), cast_text), chars))
    story_after = (previous.get("story", []) + [doc["summary"]] if doc.get("summary") else previous.get("story", []))[-STORY:]
    json.dump({"name": doc["name"], "cast": [c["name"] for c in cast], "segments": result, "fallbacks": fallbacks, "story": story_after},
              open(out_path, "w"), ensure_ascii=False, indent=1)
    lines = {}
    for s in result:
        lines[s["speaker"]] = lines.get(s["speaker"], 0) + 1
    print(f"{len(result)} segments, {fallbacks} paragraphs kept as narration, speakers: {lines}", file=sys.stderr)


if __name__ == "__main__":
    main(*sys.argv[1:5])
