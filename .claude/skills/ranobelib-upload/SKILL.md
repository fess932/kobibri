---
name: ranobelib-upload
description: Upload chapters translated by kobibri to a book on ranobelib.me through the site's own chapter form in the user's Chrome tab. Use when asked to upload, publish or "залить" chapters to ranobelib.
---

# Uploading chapters to ranobelib

Chapters go in one at a time through the site's own form at
`https://ranobelib.me/ru/book/<slug>/add-chapter`, in the user's Chrome tab, under the
user's own login. The site builds the request itself; nothing here guesses its API body.

## Rules

- **Only the chapters the user named.** Publishing is public: confirm the range before the
  first chapter. "Залей главу 2" means chapter 2 only.
- **Never upload from a server.** `api.cdnlibs.org` answers a request that is not from a
  browser with a 403 page (bot protection, measured 2026-12-15). Do not try other headers or
  user agents to get past it.
- **Skip what is held back.** A chapter queued to be translated again (a `.redo` marker
  beside it) still has the old text; `chapters.py` marks it and the form step refuses it.
  When the glossary changes a form, queue the chapters that use the old one (grep the
  translations for it and create the markers); that queue is the only list of what is
  stale. Upload only chapters marked `ok`.
- **Skip numbers already on the site.** Check the site's list first (step 3).
- The title field gets the full heading, `Глава N. Название` (chapter 1 was entered so by
  hand). The owner does not trust how the site displays the number field, so the number
  stays in the title even though it also has its own field. `chapters.py` builds it.
- A new chapter shows "На модерации" on the site. That is normal.

## Steps

1. Serve the chapters (background; prints one line per chapter, then `serving …`):

   ```
   SCRATCH=<scratchpad> python3 .claude/skills/ranobelib-upload/chapters.py <book> <from> <to>
   ```

   `<book>` is the folder under `/srv/composes/kobibri/data/imports/translations/freewebnovel/`
   on 192.168.0.200, e.g. `florida-man-in-magus-world-unleashing-liberty-and-freedom`.
   It fetches `default/chapter-N.json` over ssh and serves `<n>.json` and `index.json` on
   `http://127.0.0.1:8765`. Chrome asks once whether ranobelib.me may reach the local
   network; the user allowed it on 2026-12-15. If a fetch hangs, that prompt is back: ask
   the user, never click it.

2. Tell the user which chapters are `ok` and which are held back, and get the range
   confirmed.

3. In the ranobelib tab, list what the site already has:

   ```js
   const h = {Authorization: 'Bearer ' + JSON.parse(localStorage.auth).token.access_token, 'Site-Id': '3'};
   (await (await fetch('https://api.cdnlibs.org/api/manga/<slug>/chapters', {headers: h})).json()).data.map(c => c.volume + '/' + c.number)
   ```

4. For each chapter: navigate the tab to `https://ranobelib.me/ru/book/<slug>/add-chapter`,
   then fill the form (replace `N`):

   ```js
   const d = await (await fetch('http://127.0.0.1:8765/N.json')).json();
   if (d.problems.length) throw new Error('held back: ' + d.problems.join('; '));
   await new Promise(r => setTimeout(r, 1000));
   const set = (el, v) => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, v); el.dispatchEvent(new Event('input', {bubbles: true})); el.dispatchEvent(new Event('change', {bubbles: true})); };
   set(document.querySelector('input[placeholder="Том"]'), d.volume);
   set(document.querySelector('input[placeholder="Глава"]'), d.number);
   set(document.querySelector('input[placeholder="Название главы"]'), d.name);
   const ed = document.querySelector('.ProseMirror').editor;
   ed.commands.setContent(d.doc, true);
   ({number: d.number, name: d.name.slice(0, 50), want: d.doc.content.length, got: ed.getJSON().content.length})
   ```

   `want` and `got` must match. Then click «Создать» (top right of the form). The tab moves
   to `/ru/manga/<slug>/chapter/<volume>/<number>`, the new chapter's edit page: that is
   the success signal. Wait a few seconds between chapters.

5. Re-run the list from step 3 to confirm, report what went up, and stop the background
   server.

## Format

`chapters.py` turns each paragraph of the translation into a ProseMirror paragraph and a
line break inside a paragraph into `hardBreak`, the same document the site editor saves
(chapter 1, entered by hand, is 103 plain-text paragraphs). The editor has no tables;
bold and italics do not exist in the translation, which keeps paragraphs of plain text.
