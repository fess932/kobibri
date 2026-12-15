"""Score a chapter's markup against the gold labels: who speaks each line.

usage: python3 eval.py markup.json gold/<book>-<n>.json gold/<book>-cast.json

The gold holds no text of the book: each line is a paragraph number, the first words of the line
and the speakers accepted for it. A segment that holds no gold line is narration. A speaker's
name is mapped to the character through the cast's aliases.
"""
import json, re, sys

NARRATOR = "Рассказчик"


def norm(text):
    return " " + " ".join(re.findall(r"[^\W\d_]+", text.lower().replace("ё", "е"))) + " "


def canon(cast):
    names = {}
    for name, aliases in cast.items():
        for a in [name] + aliases:
            names[a.lower()] = name
    return lambda speaker: names.get(speaker.lower(), speaker)


def score(segments, gold, cast):
    to_char = canon(cast)
    found, errors = set(), []
    lines_ok = narration_ok = narration = 0
    for seg in segments:
        said = to_char(seg["speaker"])
        text = norm(seg["text"])
        hits = [i for i, g in enumerate(gold) if g["p"] == seg["p"] and norm(g["q"]) in text and i not in found]
        if not hits:
            narration += 1
            if said == NARRATOR:
                narration_ok += 1
            else:
                errors.append(f"[{seg['p']}] narration voiced by {seg['speaker']}: {seg['text'][:60]}")
            continue
        for i in hits:
            found.add(i)
            if said in gold[i]["s"]:
                lines_ok += 1
            else:
                errors.append(f"[{seg['p']}] {'/'.join(gold[i]['s'])} voiced by {seg['speaker']}: {seg['text'][:60]}")
    missing = [f"[{g['p']}] not found: {g['q']}" for i, g in enumerate(gold) if i not in found]
    return {"lines": len(gold), "lines_ok": lines_ok, "narration": narration, "narration_ok": narration_ok,
            "errors": errors, "missing": missing}


def main(markup_path, gold_path, cast_path):
    r = score(json.load(open(markup_path))["segments"], json.load(open(gold_path))["lines"], json.load(open(cast_path)))
    for e in r["errors"] + r["missing"]:
        print(e)
    print(f"lines {r['lines_ok']}/{r['lines']} ({100 * r['lines_ok'] / r['lines']:.0f}%), "
          f"narration {r['narration_ok']}/{r['narration']}, not found {len(r['missing'])}")


def selfcheck():
    cast = {"Рассказчик": [], "Предок": ["Лео"]}
    gold = [{"p": 1, "q": "Помни, кто ты", "s": ["Предок"]}]
    segs = [{"p": 1, "speaker": "Лео", "text": "Помни, кто ты есть!"},
            {"p": 1, "speaker": "Феликс", "text": "Он ушёл."}]
    r = score(segs, gold, cast)
    assert (r["lines_ok"], r["narration_ok"], r["narration"], len(r["errors"])) == (1, 0, 1, 1), r


if __name__ == "__main__":
    selfcheck()
    main(*sys.argv[1:4])
