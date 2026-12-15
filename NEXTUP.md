# Next up: real srv3/json3 caption files

Written 2026-12-14 to pick up in a fresh session.

## Goal

Find out whether YouTube's `json3` and `srv3` caption formats carry per-word
timing (see "To investigate" in [docs/PLAN_smoosh.md](docs/PLAN_smoosh.md)). If
they do, parse them, so the smoosher can break paragraphs at real pauses instead
of estimated ones. Write the parsers against real files, not from memory.

## Where things stand

- **Smoosher rework is committed.** `ProcessTranscript` normalizes whitespace,
  breaks paragraphs by size at sentence ends, falls back to estimated pauses,
  and keeps the index exact. The fixtures are `testdata/test_transcript.json`
  and `testdata/more_advanced_testing.json`.
- **`-input` is done but not committed:** `captions.go`, `captions_test.go`,
  `cmd/yttranscript/main.go` and `README.md`. `ParseTranscript` reads plain
  timedtext XML and `-raw` JSON. It recognizes `srv3` (`<timedtext>` root) and
  `json3` (`events` key) and returns `ErrUnsupportedFormat` for them, which is
  where the new parsers go. Tests pass (`go test -short ./...`).
- **The fetcher strips `&fmt=srv3`.** The ANDROID_VR track URLs already ask for
  `srv3`, and `fetchTranscriptXML` (fetcher.go) removes it to get the plain
  format.

## Blocker: YouTube is blocking captions from both networks we tried

- **Home IP.** Caption downloads get HTTP 429 or Google's "Sorry..." page, even
  from real Chrome (turning on CC shows nothing). It has lasted more than a day.
  The player API also returned "Sign in to confirm you're not a bot" to the
  ANDROID_VR client. Video playback still works.
- **DigitalOcean droplet (`do-ams`).** yt-dlp got "Sign in to confirm you're not
  a bot" on the first request: it's a datacenter IP. The droplet has yt-dlp
  2026.12.12 at `/usr/local/bin/yt-dlp` and an empty `~/captions`; remove them
  with `rm /usr/local/bin/yt-dlp; rmdir ~/captions`.
- **Not tried with cookies, on purpose.** Don't pair the user's Google session
  with automated traffic or a datacenter IP.
- **Don't test from home until it clears.** Each attempt may reset the block. At
  most, try CC in Chrome once a day.
- **Possible cause still running:** nothing on this machine fetches YouTube (no
  cron, timers or processes as of 2026-12-13). nzxt and pauls-mac-mini, both on
  the tailnet, haven't been checked for scheduled YouTube jobs.

## Next step: capture over the phone's hotspot

This machine (pstuart-MME2S) uses wired Ethernet (`eno1`); Wi-Fi is
`wlp195s0`. Ethernet must be off during the test, or traffic (IPv6 especially)
still leaves from home.

1. Get a current yt-dlp. The apt one (2026.03.17) is too old. Download the
   `yt-dlp` release file and check it against the release's `SHA2-256SUMS`.
2. The user connects Wi-Fi to the phone hotspot.
3. With the user's OK: `nmcli dev disconnect eno1`. Check that
   `ip route get 1.1.1.1` and `ip -6 route get 2001:4860:4860::8888` both go
   via `wlp195s0`. The Claude Code session and Tailscale drop briefly.
4. Fetch, pausing between videos:

   ```sh
   yt-dlp --skip-download --write-auto-subs --write-subs --sub-langs en \
     --sub-format json3 -o "%(id)s.%(ext)s" "https://www.youtube.com/watch?v=<id>"
   ```

   - `sGvtNlQ6sFs`: auto-generated captions. If it works, fetch `srv3` too.
   - `MqC3tudPH6w`: manual captions.
5. `nmcli dev connect eno1`.
6. Copy the files into `testdata/`.

If the hotspot is blocked too, YouTube is blocking more than the home IP, and
the plan needs rethinking.

## After the files arrive

1. Check whether word timing exists: `segs[].tOffsetMs` in `json3`,
   `<s t="…">` in `srv3`. Manual tracks probably have none.
2. Add `json3` (and `srv3` if useful) to `ParseTranscript`, tested against the
   real files.
3. If word timing exists, carry it in the parsed data and use real gaps for
   paragraph breaks, keeping estimated pauses for tracks without it. Decide
   whether the fetcher should stop stripping `fmt=srv3`.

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
