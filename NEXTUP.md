# Next up: real srv3/json3 caption files

Written 2026-12-14 to pick up in a fresh session.

## Goal

Find out whether YouTube's `json3` and `srv3` caption formats carry per-word
timing (see "To investigate" in [docs/PLAN_smoosh.md](docs/PLAN_smoosh.md)). If
they do, parse them, so the smoosher can break paragraphs at real pauses instead
of estimated ones. Write the parsers against real files, not from memory.

## Where things stand (2026-12-15)

Done:

- **Access works from the T-Mobile Home Internet line** with the `VISIONOS`
  Innertube client (settings copied from yt-dlp). ANDROID_VR got "Sign in to
  confirm you're not a bot" on the phone hotspot. Network-by-network results
  are in [Test_YT_Access.md](Test_YT_Access.md).
- **Word timing exists** in auto-generated tracks: `segs[].tOffsetMs` in
  `json3`, `<s t>` in `srv3`. Real files are in
  `testdata/msh1mcQhMTQ.auto.{json3,srv3}`.
- **`ParseTranscript` reads `json3` and `srv3`** and fills
  `TranscriptLine.Words` with each word's start time.
- **The smoosher uses word times for pauses** where both cues have them, and
  falls back to the cue-level estimate elsewhere.
- **The fetcher downloads `json3`**, so live fetches get word times too. It
  reads the watch page only until it has the API key and visitorData (both
  in the first ~64 KB of ~1.5 MB). On T-Mobile, 2026-12-15 15:53, VISIONOS
  *without* visitorData got "not a bot", so it needs the page; ANDROID_VR got
  "not a bot" with and without it, on both mobile networks.

Not yet checked:

- **A live fetch with the json3 download** hasn't run against YouTube yet. Run
  step 4 of Test_YT_Access.md on the T-Mobile line.
- **Manual tracks in `json3`/`srv3`**: the parsers handle one-piece cues with
  no word times, but only synthetic examples were tested. `MqC3tudPH6w` is a
  manual-caption video to capture: `scripts/check_access.sh MqC3tudPH6w`
  (see "Quick run on the Mac" in Test_YT_Access.md).
- **Home IP:** blocked for captions since 2026-12-13. Check CC in Chrome at
  most once a day.

## Ideas for after that

- Break paragraphs at long pauses between words inside a cue, not only at cue
  boundaries. Auto-generated cues are only 5 to 7 words, so this is minor.

## Longer term: browserbuddy as the fetcher

browserbuddy (sibling repo) proxies through a real Chrome tab. It can't get
around an IP block, but low-volume, real-player traffic should avoid causing
one. Planned YouTube task: open the video in a background tab, turn on
captions, catch the player's `timedtext` request with
`chrome.webRequest` (it carries the `pot` proof-of-origin token), fetch it again
with `&fmt=json3`, and return the file. yt-transcript reads that file with
`-input`.

- Use a separate, signed-out Chrome profile.
- Before editing browserbuddy, ask whether the Antigravity (`agy`) session that
  had it open is still working there. Its NEXT.md puts YouTube at Phase 5.
- The `pot` behaviour above is from memory and hasn't been checked.

## Also open

- yt-dlp could serve as an alternative fetcher (client fallback, `pot`
  plugins), writing `json3` for `-input`. Its default subtitle format is
  WebVTT, which `-input` doesn't read.
- Byte vs. character offsets for Python/JS consumers (docs/PLAN_smoosh.md).
