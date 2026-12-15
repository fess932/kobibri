"""Build a book's character registry: one entry per character, with every name it goes by and its gender.

usage: python3 registry.py glossary.json chapters_dir out.json
       python3 registry.py --finish registry.json chapters_dir   (only the last two steps, in place)

chapters_dir holds the book's translated chapters as the import job keeps them (NNNNN.json).
The glossary's persons are taken most mentioned first, a batch at a time; for each name Gemma sees
where it occurs in the book and the registry so far, and says whether it is a character already
known (another name for them) or a new one, with gender and a short note. Then characters of one name are merged, and
Gemma is asked whether the book's system speaks as one of the characters (an AI assistant):
if so, "Система" becomes another name of that character.
"""
import glob, json, os, re, sys
from markup import ask

BATCH = 25
SNIPPETS = 2
SNIPPET_CHARS = 220

PROMPT = """You build the list of characters of a Russian novel for its audiobook, so that every
character is voiced by one actor whatever name the text calls them by.

Characters known so far (id — name — other names — gender — who they are):
{known}

New names from the book's glossary, each with where it occurs in the text:
{names}

For each new name decide:
- it is another name of a known character (a full name, a title with the name, a nickname,
  a pet name): give that character's id;
- or it is a new character: give the name the text uses for them most, the gender ("m", "f" or
  "?" when the text does not show it), and who they are in at most twelve Russian words;
- or it is not a character who could speak (a title alone, a form of address like "мистер",
  a group, a thing): answer "skip".
Two people who share a surname are different characters.

Answer with JSON only:
{{"names": [{{"name": "<new name as given>", "same_as": <id or null>, "skip": <true|false>,
  "canonical": "<name>", "gender": "m|f|?", "about": "<who>"}}]}}"""


def load_book(chapters_dir):
    out = []
    for path in sorted(glob.glob(os.path.join(chapters_dir, "*.json"))):
        d = json.load(open(path))
        out.append("\n".join([d.get("name", "")] + d.get("paragraphs", [])))
    return "\n".join(out)


def stem(name):
    return r"\b" + r"\s+".join(re.escape(w[: max(4, len(w) - 2)]) + r"\w*" for w in name.split())


def snippets(text, name):
    found = []
    for m in re.finditer(stem(name), text):
        a, b = max(0, m.start() - SNIPPET_CHARS // 2), m.end() + SNIPPET_CHARS // 2
        found.append("…" + text[a:b].replace("\n", " ") + "…")
        if len(found) == SNIPPETS:
            break
    return found


def known_text(chars):
    return "\n".join(f"{i} — {c['name']} — {', '.join(c['aliases']) or '-'} — {c['gender']} — {c['about']}"
                     for i, c in enumerate(chars)) or "(none yet)"


SYSTEM = """In a Russian novel, a "system" shows messages to the hero (lines in <angle brackets>).
Some books give the system a persona, a character who speaks through it (an AI assistant, a spirit);
in others its messages are impersonal notifications.

Messages of the system and the text around them:
{snippets}

Characters of the book (id — name — who they are):
{known}

Does the system speak as one of these characters? Answer with JSON only:
{{"speaker": <id of that character, or null if the messages are impersonal>}}"""


def merge_same(chars):
    out = {}
    for c in chars:
        if c["name"] in out:
            o = out[c["name"]]
            o["aliases"] += [a for a in c["aliases"] if a not in o["aliases"]]
            o["mentions"] = o.get("mentions", 0) + c.get("mentions", 0)
            if o["gender"] == "?":
                o["gender"] = c["gender"]
        else:
            out[c["name"]] = c
    return list(out.values())


def system_persona(chars, text):
    lines = [m.start() for m in re.finditer(r"<[^<>\n]{20,}>", text)]
    if len(lines) < 5:
        return chars
    step = max(1, len(lines) // 8)
    snips = ["…" + text[max(0, i - 150):i + 250].replace("\n", " ") + "…" for i in lines[::step][:8]]
    top = sorted(chars, key=lambda c: -c.get("mentions", 0))[:20]
    known = "\n".join(f"{i} — {c['name']} — {c['about']}" for i, c in enumerate(top))
    try:
        who = ask(SYSTEM.format(snippets="\n".join(snips), known=known), key="speaker", max_tokens=200)
    except Exception as e:
        print(f"system persona: {e}", file=sys.stderr)
        return chars
    if isinstance(who, int) and 0 <= who < len(top):
        if "Система" not in top[who]["aliases"]:
            top[who]["aliases"].append("Система")
        print(f"the system speaks as {top[who]['name']}", file=sys.stderr)
    else:
        print("the system is impersonal", file=sys.stderr)
    return chars


def finish(chars, text):
    return system_persona(merge_same(chars), text)


def main(glossary_path, chapters_dir, out_path):
    text = load_book(chapters_dir)
    entries = json.load(open(glossary_path))["entries"]
    names = {e["ru"] for e in entries if e.get("kind") in ("person", "nickname") and e["ru"][:1].isupper()}
    count = {n: len(re.findall(stem(n), text)) for n in names}
    order = sorted((n for n in names if count[n]), key=lambda n: -count[n])
    print(f"{len(order)} names occur in the book", file=sys.stderr)

    chars = []
    for start in range(0, len(order), BATCH):
        batch = order[start:start + BATCH]
        listing = "\n".join(f"- {n} ({count[n]} times): " + " | ".join(snippets(text, n)) for n in batch)
        try:
            answers = ask(PROMPT.format(known=known_text(chars), names=listing), key="names", max_tokens=6000)
        except Exception as e:
            print(f"batch {start}: {e}", file=sys.stderr)
            continue
        for a in answers:
            name = a.get("name")
            if name not in batch or a.get("skip"):
                continue
            same = a.get("same_as")
            if isinstance(same, int) and 0 <= same < len(chars):
                if name != chars[same]["name"] and name not in chars[same]["aliases"]:
                    chars[same]["aliases"].append(name)
            else:
                canonical = a.get("canonical") or name
                chars.append({"name": canonical, "aliases": [name] if name != canonical else [],
                              "gender": a.get("gender") if a.get("gender") in ("m", "f") else "?",
                              "about": a.get("about", ""), "mentions": count[name]})
        print(f"names {start}-{start + len(batch) - 1}: {len(chars)} characters", file=sys.stderr)

    chars = finish(chars, text)
    json.dump({"characters": chars}, open(out_path, "w"), ensure_ascii=False, indent=1)


def selfcheck():
    a = [{"name": "Феликс", "aliases": ["Лорд Феликс"], "gender": "m", "about": "", "mentions": 5},
         {"name": "Феликс", "aliases": ["Ариэль"], "gender": "?", "about": "", "mentions": 2}]
    m = merge_same(a)
    assert len(m) == 1 and m[0]["aliases"] == ["Лорд Феликс", "Ариэль"] and m[0]["mentions"] == 7, m


if __name__ == "__main__":
    selfcheck()
    if sys.argv[1] == "--finish":
        reg = json.load(open(sys.argv[2]))
        reg["characters"] = finish(reg["characters"], load_book(sys.argv[3]))
        json.dump(reg, open(sys.argv[2], "w"), ensure_ascii=False, indent=1)
    else:
        main(*sys.argv[1:4])
