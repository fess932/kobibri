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
- **Skip what is held back.** A chapter queued to be translated again still has the old
  text; kobibri marks it `queued` and the form step refuses it.
  When the glossary changes a form, queue the chapters that use the old one (grep the
  translations for it and create the markers); that queue is the only list of what is
  stale. Upload only chapters marked `ok`.
- **Skip numbers already on the site.** Check the site's list first (step 3).
- **Never upload into a title the moderator rejected.** Before the first chapter, read the
  notifications (`/api/notifications?page=1&notification_type=other&read_type=all`) for the
  title. A rejected title takes its chapters down with it (The Exploding Brain Hole, 2026-12-18:
  title rejected for "нет кит названия", 49 of 50 uploaded chapters removed). Stop and tell
  the owner the reason instead.
- The title field gets only `Глава N`; the chapter's name opens the text as a level 2
  heading, centred (owner, 2026-12-16: the title field is capped at 160 characters). The owner does
  not trust how the site displays the number field, so the number stays in the title even
  though it also has its own field. kobibri builds both. Florida Man 1–30 were moved to this
  format on their edit pages (2026-12-16).
- A new chapter shows "На модерации" on the site. That is normal. A moderator can reject
  it: a notification says so with no reason, and the rejected chapters drop out of the
  chapters list (I Have Quirky Notes 1–30, 2026-12-16; the re-uploaded chapter 1 was then accepted, so
  probably a misclick). Stop and tell the owner then.

## Steps

1. Get the chapters link. kobibri serves them itself, readable from ranobelib.me pages
   without signing in, behind the same pass the web reader uses (about a day, then a
   fresh one; a server restart also changes it, the old link answers 404). Open `https://books.feziv.com/imports/<book id>/publish` in the user's Chrome
   (signed in there) and read it:

   ```js
   document.querySelector('#pub-chapters').value
   ```

   It ends in `/chapters.json`: the list, each `{index, volume, number, name, done, queued}`.
   One chapter is the same path with `/chapters/<index>.json`, adding `doc`.
   The Florida Man book id is `1f919197-eace-476f-a728-45d9cec9d626`.

2. Tell the user which chapters are done and not queued, and get the range confirmed.

3. In the ranobelib tab, list what the site already has:

   ```js
   const h = {Authorization: 'Bearer ' + JSON.parse(localStorage.auth).token.access_token, 'Site-Id': '3'};
   (await (await fetch('https://api.cdnlibs.org/api/manga/<slug>/chapters', {headers: h})).json()).data.map(c => c.volume + '/' + c.number)
   ```

4. For each chapter (`LINK` is the link from step 1): navigate the tab to `https://ranobelib.me/ru/book/<slug>/add-chapter`,
   then fill the form (replace `N`):

   ```js
   const d = await (await fetch(LINK.replace(/chapters\.json$/, 'chapters/N.json'))).json();
   if (d.queued) throw new Error('held back: queued for retranslation');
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
   the success signal, though it sometimes never comes: check the list from step 3
   before clicking again. Wait 15 seconds between chapters (owner,
   2026-12-16). Too soon and «Создать» shows a seconds countdown and does nothing: wait it
   out and click again. Right after navigating, the form fields may not exist yet: wait for
   them before filling.

5. Re-run the list from step 3 to confirm and report what went up.

## Many chapters: run it in the page

For more than a handful, drive the form from a ranobelib.me page instead of one tool call
per chapter (2026-12-21, about 200 chapters over three books). Open any ranobelib.me page
and leave the tab alone; the script loads `/ru/book/<slug>/add-chapter` into a same-origin
iframe, fills it as in step 4 through the iframe's own `HTMLInputElement` and `Event`,
clicks «Создать», and counts a chapter as made only when the site's chapter list (step 3)
has its `volume/number`; the redirect sometimes never comes although the chapter is made.
Before each chapter it checks that list too, so a rerun never makes a duplicate. It waits
20 seconds after each chapter; on «Превышен лимит запросов» (seen after eight chapters with
no pause) it waits 3 minutes and tries again. Progress goes to `window.__log`, read it with
short calls (a tool call times out at 45 s). Navigating that tab stops the run.

## Updating a chapter already on the site

After a retranslation, a chapter the site has gets the new text on its edit page,
`https://ranobelib.me/ru/manga/<slug>/chapter/<volume>/<number>`. It has the same fields and
editor as the add form, but its Том and Глава fields load empty: fill them as in step 4
(check first that the title field starts with `Глава N`, so it is the right page), then
click «Сохранить» (top right). The page stays put; confirm through the API instead:

```js
const r = await (await fetch(`https://api.cdnlibs.org/api/manga/<slug>/chapter?number=N&volume=1`, {headers: h, cache: 'no-store'})).json();
// r.data.name and r.data.content.content (ProseMirror paragraphs) must equal d.name and d.doc
```

Measured 2026-12-15 on chapters 1–7: saving replaced the text and the title in place.

## Format

kobibri (`internal/web/publish.go`, `editorDoc`) puts the chapter name first as a `heading`
(the editor allows levels 1–6), then turns each paragraph of the translation into a ProseMirror paragraph and a
line break inside a paragraph into `hardBreak`, the same document the site editor saves
(chapter 1, entered by hand, is 103 plain-text paragraphs). The editor has no tables;
bold and italics do not exist in the translation, which keeps paragraphs of plain text.
