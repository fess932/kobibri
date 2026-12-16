# Player for voiced chapters: plan

Owner, 2026-12-16: pressing play on a voiced chapter opens a popup. Along the bottom is a
progress bar drawn as the sound's waveform. The chapter text follows the voice and highlights
the sentence being spoken. The player is its own package so other pages can reuse it.
Delete this file once the work is done and the lasting facts have moved to NOTES.md.

## What exists

- A chapter's audio is `audio/books/<book>/chapters/NNNNN.opus`. Its spoken text is
  `NNNNN.json`, a list of `{tag, text}` segments. `audiobook.Mark` builds the segments and
  Gemma spells the numbers out.
- `TTS.Chapter` voices the segments in parts of about 900 characters (13 for a chapter
  1500 words long). It joins the parts with 400 ms of zero samples.
- The publish page plays a chapter through `app.js`, using a single `Audio` behind a
  `.play` button.

## Measured (chapter 1 of Quirky Notes, 18:28, 10 608 characters, 13 parts)

The gaps between parts cannot be found by silence alone:

- At an amplitude under 20/32768 for at least 350 ms there are 20 such runs, but only 12
  part boundaries.
- Natural pauses are as long as the joins (0.4–0.6 s).

So a new chapter records its part durations when it is voiced, which makes the boundaries
exact. An already voiced chapter estimates them from character counts, and each estimate
snaps to the nearest silent run.

## Steps

1. ✓ **Paragraphs in segments.** `audiobook.Segment` gets `Para` (`"p"`), and `Mark` fills it
   in (0 is the title). An old file without it is shown one segment per paragraph.
2. ✓ **Part durations.** `TTS.Chapter` also returns the duration of each part. `voiceNext`
   writes them to `NNNNN.parts.json`.
3. ✓ **Package `internal/player`.**
   - `Track{Duration, Peaks, Cues}` and `Cue{Start, End, Text, Para, Head}`.
   - `Peaks(samples, n)` computes the waveform: the maximum per bucket, normalised.
   - `player.js` and `player.css` are embedded, with `Assets` serving them.
   - It knows nothing about books or the TTS.
4. ✓ **Building a track** (`audiobook.BuildTrack(wav, segs, parts)`).
   - Peaks come from the PCM.
   - Part spans come from the recorded durations, or else from estimates snapped to silence.
   - Within a part, the time is split by characters over the sentences, and each sentence
     boundary snaps to a pause within ±2 s.
5. ✓ **Cache and route.**
   - `Library.ChapterTrack` caches `NNNNN.track.json` and rebuilds it when the audio is
     newer. It decodes the opus through ffmpeg (`ToWAV`).
   - The route is `GET /imports/{id}/audio/{index}/track`.
6. ✓ **The popup** (`player.js`), a native `<dialog>`:
   - At the top, the title and a close button.
   - Below that, the text as paragraphs of sentence spans. The current one is highlighted
     and scrolled into the middle. If the reader scrolls away, following stops, and a
     «к текущему» button brings it back. Clicking a sentence jumps to it.
   - At the bottom: play/pause, ±15 s, the time, a waveform canvas (the part played in
     accent; click or drag to seek, hover to preview) and the speed (1×–2×).
   - Keys: space, ← →, Esc.
   - The position per chapter is kept in localStorage.
   - Closing the popup keeps playing. The button in the row shows the time, and clicking it
     opens the popup again.
   - Theme colours come from the page's CSS variables, light and dark.
7. ✓ **Publish page.** The chapter button opens the popup. The voice samples keep the old
   inline play.
8. ✓ **Tests:**
   - `Mark` fills `Para`.
   - `Peaks`.
   - `BuildTrack` on a synthetic WAV, with known parts and with snapping.
   - The route's JSON.
   - Then the popup is checked by hand in the browser, on chapter 1 of Quirky Notes.
9. **Afterwards.** The voiced title reads «Chapter 1. 001-Чэнь Ю». It should be «Глава 1.
   Чэнь Ю», the same as the site heading.

## Not now

- Highlighting word by word. That needs speech recognition or forced alignment, which is
  not in the stack.
- Playing in the background across pages.
