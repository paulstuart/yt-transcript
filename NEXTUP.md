# Next Up

Updated 2026-12-16. What's built is described in [README.md](README.md) and
the git history; this file lists only what's still open.

## Open Items

- **Watch chug's first days.** It has only been tested offline and in short
  runs. Check `chug.log` and the viewer for blocks, many failures, or a cap
  that's too high or too low for the network.
- **Home IP:** blocked for captions since 2026-12-13. Check CC in a signed-out
  browser at most once a day. Network results are in
  [Test_YT_Access.md](Test_YT_Access.md).
- **VISIONOS is the only client that works** (since 2026-12-15). ANDROID_VR
  gets the bot check on every network tried. When VISIONOS stops working,
  look at yt-dlp's current client settings in
  `yt_dlp/extractor/youtube/_base.py` (a clone is at
  `~/CODE/github.com/yt-dlp/yt-dlp`).
- **Language fallback.** With no track in the requested language, the fetcher
  takes the first track in any language (for example `sGvtNlQ6sFs`, which only
  has Ukrainian auto captions). Decide whether that should fail instead.
- **Character offsets.** Index offsets are bytes. Decide whether to also offer
  character offsets for Python and JavaScript consumers.

## Smaller Ideas

- Break paragraphs at long pauses between words inside a cue, not only at cue
  boundaries. Auto-generated cues are only 5 to 7 words, so this is minor.
- Use yt-dlp as a fallback fetcher (client fallback, `pot` plugins), writing
  `json3` for `-input`. Its default subtitle format, WebVTT, isn't read.

## Longer Term

### browserbuddy as the Fetcher

browserbuddy (sibling repo) proxies through a real Chrome tab. It can't get
around an IP block, but low-volume, real-player traffic should avoid causing
one. Planned YouTube task: open the video in a background tab, turn on
captions, catch the player's `timedtext` request with `chrome.webRequest` (it
carries the `pot` proof-of-origin token), fetch it again with `&fmt=json3`,
and return the file. yt-transcript reads that file with `-input`.

- Use a separate, signed-out Chrome profile.
- Before editing browserbuddy, ask whether the Antigravity (`agy`) session that
  had it open is still working there. Its NEXT.md puts YouTube at Phase 5.
- The `pot` behaviour above is from memory and hasn't been checked.

### Whisper for an Independent Transcript

Pulling the audio and running a local speech-to-text model such as Whisper
would give an independent, word-timed transcript to compare against YouTube's.
That would be a separate pipeline tool, not part of the smoother.

### The Rest of the Pipeline

Steps 3 to 5 in [docs/GOAL.md](docs/GOAL.md): summaries and keywords, a UI
over them, and an agent over the whole knowledge base.
