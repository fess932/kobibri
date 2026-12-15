"""Mark up a translated chapter for an audiobook: who voices each piece of text.

usage: python3 markup.py chapter.json out.json [registry.json [previous-markup.json]]

Without a registry (the default, for a book read in one voice) no model names speakers: code tells
narration from lines by the typography, and Gemma only spells out numbers.
With one, Gemma names the speaker of each line, as below.

Code cuts paragraphs at dashes, «quotes» and <system messages>, fixes shouting capitals and
sounds (*БАХ*). Gemma only names the speaker of each piece of a paragraph with dialogue, by
number from the chapter's cast (from registry.py); paragraphs without dialogue are narration.
Pieces of one speaker are glued back. Numbers are spelled out by Gemma in one request.
previous-markup.json gives the story so far and the end of the chapter before, as ntranslate does.
"""
import difflib, json, re, sys, urllib.request

API = "http://127.0.0.1:1234/v1/chat/completions"
MODEL = "gemma-4-12b-it-q6_k"
NARRATOR = "Рассказчик"
CHUNK = 60          # pieces per request
BEFORE = 8          # labelled pieces shown from before
STORY = 3           # summaries of previous chapters kept

PROMPT = """Audiobook of a Russian novel: who voices each numbered piece?

Story so far:
{story}

Speakers:
0 — narration, attributions ("сказал он"), quoted words nobody says aloud
{cast}

Just before:
{before}

Text (¶ paragraph; unnumbered lines are context):
{pieces}

Answer JSON {{"s": {{"<piece>": <speaker number>}}}}. Someone not in the list: a short role as a string ("Рыцарь")."""

NUMBERS = """Write every number and unit in these Russian texts in words, in the right case and gender
("60 см" -> "шестьдесят сантиметров"). Change nothing else.

{texts}

Answer JSON {{"t": {{"<id>": "<text>"}}}}"""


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


def fix_caps(text):
    """A run of words in CAPITALS is shouting: normal case reads better. A lone capital word may be
    an abbreviation (НАТО, ИИ) and stays."""
    run = r"\b[А-ЯЁA-Z][А-ЯЁA-Z-]*\b(?:[\s,!?.…:;—-]+\b[А-ЯЁA-Z][А-ЯЁA-Z-]*\b)+"
    def lower(m):
        if len(re.findall(r"\w", m.group(0))) < 6:
            return m.group(0)  # "Я И", "ИИ НАТО": too short to be shouting
        low = re.sub(r"([.!?…]\s+)(\w)", lambda x: x.group(1) + x.group(2).upper(), m.group(0).lower())
        opens = not re.search(r"\w", text[:m.start()]) or re.search(r"[.!?…]\s*$", text[:m.start()])
        return low[0].upper() + low[1:] if opens else low
    return re.sub(run, lower, text)


def pieces(paragraph):
    """Cut a paragraph at dashes, «quotes» and <system messages>; each piece keeps how it joins the one
    before, so that pieces of one speaker can be glued back."""
    t = paragraph.strip()
    if not re.search(r"[^\W\d_]", t):
        return []  # ".", "— …", "—-"
    sound = re.fullmatch(r"\*([^*]+)\*", t)
    if sound:
        return [{"text": sound.group(1).strip().capitalize().rstrip("!") + "!", "join": " ", "fixed": NARRATOR}]
    out = []
    for n, part in enumerate(re.split(r"(<[^<>]*>|«[^«»]*»)", t)):
        if n % 2:
            subs, joins = [part[1:-1]], [" "]
            kinds = ["system" if part.startswith("<") else "quote"]
        else:
            subs = re.split(r"(?:^|\s)[—–]\s+", part)
            joins = [" "] + [" — "] * (len(subs) - 1)
            kinds = ["plain"] + ["dash"] * (len(subs) - 1)
        for sub, join, kind in zip(subs, joins, kinds):
            sub = re.sub(r"[*<>]", "", sub).strip().lstrip("—–- ").strip()
            if re.search(r"[^\W\d_]|\d", sub):
                out.append({"text": fix_caps(sub), "join": join, "kind": kind})
    return out


def speech_marks(paragraph, pcs):
    """Which pieces are said aloud, by Russian dialogue typography: a paragraph that opens with a dash
    is a line; after a dash, the attribution follows a line that ended in , ! ? …, and the line goes on
    after an attribution that ended in . or :; a «quote» is said after : or a sentence's end, else it
    is a quotation inside narration; a <system message> is said."""
    speech = paragraph.strip().startswith(("—", "–"))
    out, prev = [], ""
    for pc in pcs:
        if pc.get("kind") == "system":
            said = True
        elif pc.get("kind") == "quote":
            said = not prev or bool(re.search(r"[:.!?…]\s*$", prev))
        elif pc.get("kind") == "dash" and out:
            if speech and re.search(r"[,!?…]$", prev):
                speech = False
            elif not speech and re.search(r"[.:]$", prev):
                speech = True
            said = speech
        else:
            said = speech
        out.append(said)
        prev = pc["text"]
    return out


def mark_by_typography(paras):
    """Narration and lines without a model: lines of neighbouring paragraphs take turns between two
    speakers, so the voice changes its delivery at each turn of a dialogue."""
    segs, turn, last_said = [], 0, -2
    for i, p in enumerate(paras):
        pcs = pieces(p)
        marks = speech_marks(p, pcs) if i else [False] * len(pcs)  # the title is narration
        if any(marks):
            turn = turn + 1 if last_said == i - 1 else 0
            last_said = i
        for pc, said in zip(pcs, marks):
            who = f"Реплика {'АБ'[turn % 2]}" if said and not pc.get("fixed") else NARRATOR
            last = segs[-1] if segs else None
            if last and last["p"] == i and last["speaker"] == who:
                last["text"] += pc["join"] + pc["text"]
            else:
                segs.append({"p": i, "speaker": who, "text": pc["text"]})
    return segs


def dialogue(paragraph):
    t = paragraph.strip()
    return t.startswith(("—", "–")) or bool(re.search(r"[«<]|:\s*[—–]\s", t))


def spell_numbers(segments):
    """One request for every segment with digits; the voice model reads digits badly."""
    todo = {str(i): s["text"] for i, s in enumerate(segments) if re.search(r"\d", s["text"])}
    if not todo:
        return segments
    try:
        got = ask(NUMBERS.format(texts="\n".join(f"[{i}] {t}" for i, t in todo.items())), "t", max_tokens=4000)
    except Exception as e:
        print(f"numbers: {e}", file=sys.stderr)
        return segments
    out = [dict(s) for s in segments]
    for i, t in todo.items():
        new = got.get(i) if isinstance(got, dict) else None
        if isinstance(new, str) and not re.search(r"\d", new) and faithful(t, [{"text": new}]):
            out[int(i)]["text"] = new
        else:
            print(f"numbers left as digits: {t[:70]}", file=sys.stderr)
    return out


def main(chapter_path, out_path, registry_path=None, previous_path=None):
    doc = json.load(open(chapter_path))
    if "doc" in doc:  # a chapter from the publish page
        paras = [doc["name"]] + ["".join(c.get("text", "") for c in p.get("content", [])) for p in doc["doc"]["content"]]
    else:  # a chapter from the import job: its name lacks the number
        title = doc["name"] if re.match(r"глава", doc["name"], re.I) or not doc.get("number") else f"Глава {doc['number']}. {doc['name']}"
        paras = [title] + doc["paragraphs"]
    previous = json.load(open(previous_path)) if previous_path else {"segments": [], "story": []}
    story_after = (previous.get("story", []) + ([doc["summary"]] if doc.get("summary") else []))[-STORY:]
    if not registry_path:
        segs = spell_numbers(mark_by_typography(paras))
        json.dump({"name": doc["name"], "segments": segs, "story": story_after}, open(out_path, "w"), ensure_ascii=False, indent=1)
        print(f"{len(segs)} segments", file=sys.stderr)
        return
    chars = json.load(open(registry_path))["characters"]
    cast = cast_of("\n".join(paras), chars, {s["speaker"] for s in previous["segments"][-BEFORE:]})
    g = {"m": "м", "f": "ж"}
    cast_text = "\n".join(f"{n} — {c['name']} ({g.get(c['gender'], '?')}) — {c['about']}"
                          + (f"; также {', '.join(c['aliases'])}" if c["aliases"] else "") for n, c in enumerate(cast, 1))
    story = "\n".join(f"- {x}" for x in previous.get("story", [])[-STORY:]) or "- (the book begins here)"

    flat = [(i, pc) for i, p in enumerate(paras) for pc in pieces(p)]
    labels = {k: NARRATOR for k, (i, pc) in enumerate(flat) if pc.get("fixed") or not dialogue(paras[i])}
    asked = [k for k in range(len(flat)) if k not in labels]
    missing = 0
    for c in range(0, len(asked), CHUNK):
        ks = asked[c:c + CHUNK]
        while c + len(ks) < len(asked) and flat[asked[c + len(ks)]][0] == flat[ks[-1]][0]:
            ks.append(asked[c + len(ks)])  # never cut a paragraph between requests
        done = [{"speaker": labels[k], "text": flat[k][1]["text"]} for k in range(ks[0]) if k in labels]
        before = "\n".join(f"{x['speaker']}: {x['text']}" for x in (previous["segments"] + done)[-BEFORE:]) or "(nothing)"
        lines, shown = [], set()
        for k in ks:
            i = flat[k][0]
            if i not in shown:
                if i - 1 >= 0 and i - 1 not in shown and not dialogue(paras[i - 1]) and paras[i - 1].strip():
                    lines.append(f"¶ {paras[i - 1][:300]}")
                lines.append("¶")
                shown.add(i)
            lines.append(f"  [{k}] {flat[k][1]['text']}")
        prompt = PROMPT.format(story=story, cast=cast_text, before=before, pieces="\n".join(lines))
        got = {}
        for attempt in range(2):
            try:
                ans = ask(prompt, "s", max_tokens=1500)
                got = {int(k): v for k, v in ans.items() if str(k).isdigit()}
                if sum(k in got for k in ks) >= 0.9 * len(ks):
                    break
            except Exception as e:
                print(f"pieces {ks[0]}: {e}", file=sys.stderr)
        for k in ks:
            v = got.get(k)
            if isinstance(v, int) and 1 <= v <= len(cast):
                labels[k] = cast[v - 1]["name"]
            elif isinstance(v, str) and v.strip() and not v.strip().isdigit():
                labels[k] = v.strip()
            else:
                labels[k] = NARRATOR
                missing += v is None
        print(f"pieces {ks[0]}-{ks[-1]} done", file=sys.stderr)

    segs = []
    for k, (i, pc) in enumerate(flat):
        last = segs[-1] if segs else None
        if last and last["p"] == i and last["speaker"] == labels[k]:
            last["text"] += pc["join"] + pc["text"]
        else:
            segs.append({"p": i, "speaker": labels[k], "text": pc["text"]})
    segs = spell_numbers(to_registry(segs, chars))
    json.dump({"name": doc["name"], "cast": [c["name"] for c in cast], "segments": segs, "story": story_after},
              open(out_path, "w"), ensure_ascii=False, indent=1)
    count = {}
    for x in segs:
        count[x["speaker"]] = count.get(x["speaker"], 0) + 1
    print(f"{len(segs)} segments, {len(asked)} of {len(flat)} pieces asked, {missing} unanswered, speakers: {count}", file=sys.stderr)


def selfcheck():
    assert [x["text"] for x in pieces("— Помни. Мы — люди! — сказал он.")] == ["Помни. Мы", "люди!", "сказал он."]
    assert pieces("*БАХ*")[0]["text"] == "Бах!" and pieces("— …") == []
    assert fix_caps("— НЕ ПАРИСЬ С МАКИЯЖЕМ!") == "— Не парись с макияжем!" and fix_caps("Патроны НАТО.") == "Патроны НАТО."
    p = "— Помни. Мы — люди! — сказал он. — Иди."
    assert speech_marks(p, pieces(p)) == [True, True, False, True]
    p = "Его «бомба» упала. Он сказал: «Ой!»"
    assert speech_marks(p, pieces(p)) == [False, False, False, True]
    assert dialogue("— Кто?") and dialogue("Он сказал: — Да.") and not dialogue("Он ушёл — навсегда.")


if __name__ == "__main__":
    selfcheck()
    main(*sys.argv[1:5])  # chapter, out, [registry, [previous]]
