# Testing YouTube transcript access

A runbook for checking whether we can download YouTube captions from a
given network, and for capturing real `json3` and `srv3` files while we're
at it. Written 2026-12-15; it collects what we learned on 2026-12-13 and
2026-12-14.

Work through it top to bottom. Stop at the first sign of a block: more
requests can make the block last longer.

## What we know so far

| Network | Result (2026-12-13/14) |
| --- | --- |
| Home (wired, `eno1`, 192.168.1.x) | Blocked. Captions get HTTP 429, or Google's "Sorry... your computer or network may be sending automated queries" page, even in real Chrome: turning on CC shows nothing. The player API told our fetcher "Sign in to confirm you're not a bot". Video still plays. Still blocked more than a day later. |
| DigitalOcean droplet `do-ams` (Amsterdam) | Blocked on the first request: yt-dlp got "Sign in to confirm you're not a bot". Datacenter IPs are suspect from the start. |
| Phone hotspot (from the Mac, 2026-12-15) | Step 4: watch page 200, `playabilityStatus` OK, and the page HTML had `captionTracks` (`exp=xpe` URLs, which need `pot`). ANDROID_VR player API: 200 with `LOGIN_REQUIRED`, "Sign in to confirm you're not a bot". Stopped there; yt-dlp not tried. Step 3: CC in Guest Chrome worked, but slowly; captions only appeared after leaving the video and coming back. So the IP isn't blocked for the web player; YouTube is challenging the ANDROID_VR client. Step 5 (yt-dlp 2026.12.12 from git, ~15:13): `tv_samsung` client UNPLAYABLE, `visionos` client returned caption tracks with no `exp=xpe` and no `pot`, but the `timedtext` download got HTTP 429. Stopped. |
| T-Mobile Home Internet (backup line, from the Mac, 2026-12-15) | **Works, but very slow.** Step 4 (build with visionos + ANDROID_VR): timed out fetching the 1.5 MB watch page within the CLI's 10 s `-timeout`, before any player API call. Step 5 (yt-dlp, `msh1mcQhMTQ`): watch page timed out there too, but the `visionos` client got an `asr` English track and both `json3` and `srv3` downloaded. Saved as `testdata/msh1mcQhMTQ.auto.{json3,srv3}`; both have per-word timing. Step 4 retried with `-timeout 90`: **exit 0**. VISIONOS returned the tracks on the first try and the timedtext download worked (27 lines, `IsGenerated` true). Later (15:49 to 15:58), after the fetcher changed: VISIONOS *without* visitorData was refused as a bot; ANDROID_VR was refused with and without it; VISIONOS with visitorData from a partial page read worked, json3 with 168 timed words. 16:05, `scripts/check_access.sh MqC3tudPH6w`: fetcher and yt-dlp (json3, srv3) all worked; manual track, 464 lines. |

Video plays while captions fail because the two come from different Google
services. "YouTube works in my browser" doesn't mean captions will.

The block came after batch downloads and repeated test runs from home. It
covers the whole IP, so no tool on that IP gets through: not our fetcher,
not yt-dlp, not Chrome, not browserbuddy.

## Ground rules

- **Never use cookies or a signed-in Google session** with automated
  requests: no `--cookies-from-browser`, and no browserbuddy on your main
  profile. Use a signed-out Guest window or a separate profile. A block on
  an IP passes; a flagged Google account is worse.
- **No datacenter IPs** (the droplet, cloud VMs, the Tailscale exit node).
  They're blocked on sight, and routing your own browsing through one makes
  you look like a bot.
- **Keep requests few and spaced out.** This whole runbook is about 10
  requests per network. Wait at least 10 seconds between videos.
- **Stop at the first block.** Record what you saw and move to the next
  network. Don't retry on the same network that day.
- **Home network:** try CC in Chrome at most once a day until it clears.

## Test videos

| ID | Captions | Why |
| --- | --- | --- |
| `msh1mcQhMTQ` | English (a Short; CC checked in a browser 2026-12-15) | the word-timing check; short, so the caption file is small |
| `sGvtNlQ6sFs` | auto-generated, **Ukrainian** | not for the word-timing check: its `en` track is a machine translation (`lang=uk&tlang=en`), seen 2026-12-15 |
| `MqC3tudPH6w` | manual | probably has no word timing; also the source of `testdata/more_advanced_testing.json`. Captured from T-Mobile 2026-12-15: `testdata/MqC3tudPH6w.manual.{json3,srv3}`, no word timing as expected |

## Quick run on the Mac

Steps 2, 4 and 5 are scripted in
[scripts/check_access.sh](scripts/check_access.sh). On the Mac
(Pauls-Mac-mini):

- **yt-dlp** is a git clone at `~/CODE/github.com/yt-dlp/yt-dlp`. Run
  `git pull` there on the home network first. Call it through `python3`, not
  its `yt-dlp.sh`, which turns Python warnings into errors.
- **Build yttranscript** as in step 0.2.
- **Switch networks** by joining the other Wi-Fi network and unplugging
  Ethernet. The T-Mobile gateway is 192.168.12.1, and on it the shell prompt
  shows the host as `Mac`.

Then, from the repo:

```sh
YTDLP="python3 $HOME/CODE/github.com/yt-dlp/yt-dlp/yt_dlp/__main__.py" \
  scripts/check_access.sh msh1mcQhMTQ
```

To capture a manual track, pass `MqC3tudPH6w` instead.

## 0. Prepare, on the home network

Do this before switching networks, so it doesn't use the backup line's or
the phone's data.

1. **Get a current yt-dlp.** The apt one (2026.03.17) is too old, and
   yt-dlp's YouTube support changes every few weeks. Download the release
   file and check it against the release's checksums:

   ```sh
   mkdir -p ~/tmp/ytdlp && cd ~/tmp/ytdlp
   curl -fsSL -o yt-dlp https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp
   curl -fsSL -o SUMS https://github.com/yt-dlp/yt-dlp/releases/latest/download/SHA2-256SUMS
   grep " yt-dlp$" SUMS | sha256sum -c - && chmod 755 yt-dlp && ./yt-dlp --version
   ```

   The warnings about a missing JavaScript runtime (deno) and impersonation
   are fine for subtitles.

2. **Build yttranscript** from the repo:

   ```sh
   go build -o ~/tmp/ytdlp/yttranscript ./cmd/yttranscript
   ```

3. **Make an output folder:** `mkdir -p ~/tmp/captions`.

## 1. Switch networks

This machine (pstuart-MME2S) uses wired Ethernet (`eno1`). Its Wi-Fi is
`wlp195s0`. Ethernet must be off during the test, or traffic still leaves
from home. IPv6 matters most here: even with Wi-Fi up, it can go out over
Ethernet.

**Option A: T-Mobile Home Internet** (backup line). Connect either:
- Wi-Fi to the T-Mobile gateway's network, then turn off Ethernet (below);
  or
- move the Ethernet cable from the home router to the T-Mobile gateway. No
  other changes needed.

**Option B: phone hotspot.** Turn on the hotspot, connect Wi-Fi to it
(`nmcli dev wifi connect "<name>" --ask`), then turn off Ethernet.

Turn off Ethernet (not needed if you moved the cable):

```sh
nmcli dev disconnect eno1
```

Claude Code and Tailscale drop for a moment and reconnect.

Both mobile options put you on a carrier network where many real users
share each public IP (CGNAT, often IPv6-first). Google is wary of blocking
those, which is why they're our best chance. T-Mobile Home Internet and a
T-Mobile phone may share address ranges. If one is blocked, the other may
be too, but it's still worth one try.

## 2. Check the route

Both lines must name the new interface (`wlp195s0`, or `eno1` if you moved
the cable to the T-Mobile gateway) and the new gateway, not 192.168.1.1:

```sh
ip route get 1.1.1.1
ip -6 route get 2001:4860:4860::8888   # "unreachable" is fine: IPv4 only
```

If you want the public IP on record, `curl -4 https://ifconfig.me` and
`curl -6 https://ifconfig.me` will show it. That's one request each to an
outside service; it's optional.

## 3. Browser check (1 request)

In a signed-out Chrome Guest window, open
`https://www.youtube.com/watch?v=sGvtNlQ6sFs` and turn on CC.

- **Captions appear:** good, go on.
- **Nothing appears:** open DevTools, go to Network, filter `timedtext`, and
  turn CC off and on. A "Sorry..." page or a 429 in the response means this
  network is blocked. Stop here and record it.

While DevTools is open, you can capture the web player's files by hand,
which shows what the real player gets:
1. Right-click the `timedtext` request, and copy its URL. It should contain
   `pot=` (a proof-of-origin token) and `c=WEB`.
2. Open that URL in a new tab, then again with `&fmt=json3` and with
   `&fmt=srv3` added. Save each response, named like
   `sGvtNlQ6sFs.web.json3`.

## 4. Our fetcher (3 requests)

```sh
cd ~/tmp/captions
YTT_DEBUG=1 ~/tmp/ytdlp/yttranscript -video MqC3tudPH6w -raw \
  > MqC3tudPH6w.raw.json 2> fetch-debug.log
echo "exit=$?"
```

| What you see | What it means |
| --- | --- |
| exit 0, a JSON file with `Lines` | Our fetcher works on this network. |
| `no caption tracks found` | The player API refused. Check the log: `grep -o '"playabilityStatus":{[^}]*}' fetch-debug.log`. `LOGIN_REQUIRED` / "not a bot" means the IP is flagged. |
| `fetch transcript XML: HTTP 429` | The player API worked, but the caption service blocks this IP. |
| a parse error mentioning `EOF` | Empty 200 response: the caption URL wanted a `pot` token. That's a fetcher problem, not a block. |
| `fetch page: HTTP 429` | Blocked at the watch page. Stop. |

Since 2026-12-15 the fetcher downloads `json3` (`fetchTranscriptData` in
fetcher.go), so `-raw` output has per-word `words` on auto-generated
tracks. The default `-timeout` is 30 s; on a very slow line, add `-timeout 90`. Use yt-dlp to save the `json3`
and `srv3` files themselves.

## 5. yt-dlp (about 6 requests)

```sh
cd ~/tmp/captions
Y=~/tmp/ytdlp/yt-dlp
$Y --skip-download --write-auto-subs --write-subs --sub-langs en \
   --sub-format json3 -o "%(id)s.%(ext)s" "https://www.youtube.com/watch?v=sGvtNlQ6sFs"
sleep 15
$Y --skip-download --write-auto-subs --write-subs --sub-langs en \
   --sub-format json3 -o "%(id)s.%(ext)s" "https://www.youtube.com/watch?v=MqC3tudPH6w"
```

If those worked, fetch `srv3` for the auto-generated video too:

```sh
sleep 15
$Y --skip-download --write-auto-subs --sub-langs en \
   --sub-format srv3 -o "%(id)s.%(ext)s" "https://www.youtube.com/watch?v=sGvtNlQ6sFs"
```

| What you see | What it means |
| --- | --- |
| `Writing video subtitles to: ….en.json3` and no error | Works. |
| `Sign in to confirm you're not a bot` | IP flagged at the player API. Stop. Don't add cookies. |
| `Unable to download video subtitles … HTTP Error 429` | Player API fine, caption service blocks the IP. Stop. |

Always pass `--sub-format`: yt-dlp's default is WebVTT, which yttranscript's
`-input` doesn't read.

## 6. Switch back

```sh
nmcli dev connect eno1     # or move the cable back
```

Check `ip route get 1.1.1.1` goes via 192.168.1.1 on `eno1` again.

## 7. Record and hand over

1. **Write down the results** for each network tried: date, network, which
   steps worked, and the exact error where one failed. Add them to the table
   at the top of this file.
2. **Copy the files into the repo:** `testdata/` with names that say what
   they are, for example `sGvtNlQ6sFs.auto.json3`, `sGvtNlQ6sFs.auto.srv3`,
   `MqC3tudPH6w.manual.json3`, `sGvtNlQ6sFs.web.json3`.
3. **Quick look for word timing:**

   ```sh
   jq '[.events[] | select(.segs) | .segs[] | select(.tOffsetMs)] | length' sGvtNlQ6sFs.en.json3
   grep -c '<s t=' sGvtNlQ6sFs.en.srv3
   ```

   Non-zero counts mean per-word timing exists. Then the next step is the
   `json3` parser: see NEXTUP.md, "After the files arrive".

## If every network is blocked

- **Something on the home network may still be hitting YouTube** and keeping
  the block fresh. This machine was clean on 2026-12-13 (no cron, timers or
  processes). Check nzxt and pauls-mac-mini (both on the tailnet), and
  anything else behind the home router that fetches YouTube on a schedule,
  such as a media server.
- **Wait for the home IP to clear,** checking CC in Chrome once a day.
- **If mobile carrier IPs are blocked too,** YouTube is blocking more than
  one IP, and the approach needs rethinking before more testing.

## Cleanup

- `rm -rf ~/tmp/ytdlp ~/tmp/captions` once the files are in the repo.
- The droplet still has yt-dlp from 2026-12-14. Remove it with
  `ssh do-ams 'rm /usr/local/bin/yt-dlp; rmdir ~/captions'`.
