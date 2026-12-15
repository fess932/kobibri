#!/usr/bin/env python3
"""Fetch translated chapters from the kobibri host and serve them to the ranobelib tab.

usage: chapters.py <book dir under translations/freewebnovel> <from> <to> [port]

Writes <scratch>/ranobelib/<book>/<n>.json ({number, volume, name, doc, problems})
and serves that folder on 127.0.0.1:<port> with the CORS and private-network
headers Chrome needs for a fetch from https://ranobelib.me.
"""
import http.server, json, os, subprocess, sys, tempfile

HOST = "192.168.0.200"
ROOT = "/srv/composes/kobibri/data/imports/translations/freewebnovel"
# Forms the glossary has since replaced: a chapter that still has one is held
# back until it is translated again.
STALE_FORMS = ["Флорида-мэн", "Флоридский мужик", "Флоридского мужика", "Флоридскому мужику", "Флоридским мужиком"]


def doc(paragraphs):
    blocks = []
    for p in paragraphs:
        inline = []
        for i, line in enumerate(p.split("\n")):
            if i:
                inline.append({"type": "hardBreak"})
            if line.strip():
                inline.append({"type": "text", "text": line.strip()})
        blocks.append({"type": "paragraph", "content": inline} if inline else {"type": "paragraph"})
    return {"type": "doc", "content": blocks}


def fetch(book, lo, hi, out):
    names = " ".join(f"chapter-{n}.json" for n in range(lo, hi + 1))
    tar = subprocess.run(["ssh", "-o", "BatchMode=yes", HOST, f"cd {ROOT}/{book}/default && sudo tar cf - --ignore-failed-read {names} 2>/dev/null"], capture_output=True, check=False).stdout
    queued = subprocess.run(["ssh", "-o", "BatchMode=yes", HOST, f"cd {ROOT}/{book}/default && ls *.redo 2>/dev/null"], capture_output=True, text=True).stdout.split()
    raw = os.path.join(out, "raw")
    os.makedirs(raw, exist_ok=True)
    subprocess.run(["tar", "xf", "-", "-C", raw], input=tar, check=True)
    index = []
    for n in range(lo, hi + 1):
        path = os.path.join(raw, f"chapter-{n}.json")
        if not os.path.exists(path):
            index.append({"number": str(n), "missing": True})
            continue
        rec = json.load(open(path))
        text = "\n".join(rec["paragraphs"])
        problems = [w for w in STALE_FORMS if w in text or w in rec.get("name", "")]
        if f"chapter-{n}.json.redo" in queued:
            problems.append("queued for retranslation")
        number = rec.get("number") or str(n)
        name = rec.get("name", "").strip()
        title = f"Глава {number}. {name}" if name else f"Глава {number}"
        item = {"number": number, "volume": rec.get("volume") or "1",
                "name": title, "paragraphs": len(rec["paragraphs"]), "problems": problems}
        json.dump({**item, "doc": doc(rec["paragraphs"])}, open(os.path.join(out, f"{n}.json"), "w"), ensure_ascii=False)
        index.append(item)
    json.dump(index, open(os.path.join(out, "index.json"), "w"), ensure_ascii=False, indent=1)
    return index


class Handler(http.server.SimpleHTTPRequestHandler):
    def end_headers(self):
        self.send_header("Access-Control-Allow-Origin", "https://ranobelib.me")
        self.send_header("Access-Control-Allow-Private-Network", "true")
        self.send_header("Cache-Control", "no-store")
        super().end_headers()

    def do_OPTIONS(self):
        self.send_response(204)
        self.send_header("Access-Control-Allow-Headers", "*")
        self.end_headers()

    def log_message(self, *args):
        pass


def main():
    book, lo, hi = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
    port = int(sys.argv[4]) if len(sys.argv) > 4 else 8765
    out = os.path.join(os.environ.get("SCRATCH", tempfile.gettempdir()), "ranobelib", book)
    os.makedirs(out, exist_ok=True)
    for item in fetch(book, lo, hi, out):
        flag = "MISSING" if item.get("missing") else ("; ".join(item["problems"]) or "ok")
        print(f"{item['number']:>5}  {flag:<40} {item.get('name', '')[:60]}", flush=True)
    os.chdir(out)
    print(f"serving {out} on http://127.0.0.1:{port}", flush=True)
    http.server.ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()


if __name__ == "__main__":
    main()
