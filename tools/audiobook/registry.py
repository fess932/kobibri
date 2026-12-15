"""Build a book's character registry: one entry per character, with every name it goes by and its gender.

usage: python3 registry.py glossary.json chapters_dir out.json

chapters_dir holds the book's translated chapters as the import job keeps them (NNNNN.json).
The glossary's persons are taken most mentioned first, a batch at a time; for each name Gemma sees
where it occurs in the book and the registry so far, and says whether it is a character already
known (another name for them) or a new one, with gender and a short note.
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

    json.dump({"characters": chars}, open(out_path, "w"), ensure_ascii=False, indent=1)


if __name__ == "__main__":
    main(*sys.argv[1:4])
