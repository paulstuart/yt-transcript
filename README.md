# yt-transcript

A Go library and CLI for fetching YouTube transcripts as readable text.

YouTube returns transcripts as short caption segments, which are awkward to
work with as a document. This package fetches a video's captions and joins
them into "smooshed" text with paragraph breaks, plus an index that maps
positions in the text back to timestamps in the video. Auto-generated tracks
also come with each word's start time. It has its own Innertube fetcher and no
third-party dependency for fetching.

It also has tools that collect transcripts for whole channels into SQLite,
slowly and steadily, without getting your network blocked by YouTube. Read
[Staying unblocked](#staying-unblocked) before running them.

See [docs/GOAL.md](docs/GOAL.md) for the wider pipeline this is step one of.

## Installation

```bash
go install github.com/paulstuart/yt-transcript/cmd/yttranscript@latest
go install github.com/paulstuart/yt-transcript/cmd/...@latest   # all the commands
```

As a library:

```bash
go get github.com/paulstuart/yt-transcript
```

## yttranscript: one video

Writes JSON to stdout (or to `-filename`). Errors go to stderr.

```bash
yttranscript -video dQw4w9WgXcQ                      # smooshed text, metadata, index
yttranscript -video "https://youtu.be/dQw4w9WgXcQ"   # URLs work too, Shorts included
yttranscript -video dQw4w9WgXcQ -lang es             # another language
yttranscript -video dQw4w9WgXcQ -raw                 # raw caption segments
yttranscript -input saved.json3                      # smoosh a saved transcript
yttranscript -video dQw4w9WgXcQ -raw | yttranscript -input -   # fetch now, smoosh later
yttranscript -video dQw4w9WgXcQ -indent -filename rick.json
```

| Flag        | Default | Meaning                                          |
| ----------- | ------- | ------------------------------------------------ |
| `-video`    |         | Video ID or URL to fetch                         |
| `-input`    |         | Read a saved transcript instead (`-` for stdin)  |
| `-lang`     | `en`    | Transcript language code                         |
| `-raw`      | false   | Output the raw segments instead of smooshed text |
| `-indent`   | false   | Indent the JSON output                           |
| `-filename` | stdout  | Write the output to this file                    |
| `-timeout`  | 30      | Timeout for the whole fetch, in seconds          |

Give exactly one of `-video` and `-input`. `-input` takes YouTube's `json3`,
`srv3` or plain timedtext XML caption formats, or the JSON that `-raw` writes,
and works out which from the content. yt-dlp writes `json3` with
`--sub-format json3`; its default, WebVTT, isn't read. `-lang` and `-timeout`
apply only to `-video`. On a slow connection, raise `-timeout` (90 works on a
weak mobile line).

`yttranscript` doesn't check the channel tools' cooldown. Don't use it to
poke at a network YouTube is blocking.

Set `YTT_DEBUG=1` to dump HTTP requests and responses to stderr.

### yttranscript Output

```json
{
  "Info": {
    "VideoID": "dQw4w9WgXcQ",
    "VideoTitle": "",
    "Language": "English",
    "LanguageCode": "en",
    "IsGenerated": false,
    "IsTranslatable": true
  },
  "Smooshed": {
    "text": "...",
    "indexes": [{ "timestamp": 0.08, "offset": 0 }]
  }
}
```

Each index entry marks where a caption segment starts in `text`. `offset` is a
**byte** offset into the UTF-8 text, not a character offset, so Python and
JavaScript consumers need to index the encoded bytes. `VideoTitle` is not
currently filled in.

With `-raw`, the output is a `TranscriptRaw`: the same metadata fields plus
`Lines`, a list of `{ "text", "start", "duration" }` segments. On
auto-generated tracks each segment also has `words`, a list of
`{ "text", "start" }` with each word's start time in seconds. Manual tracks
have no word times.

### How a Fetch Works

A fetch makes three requests:

1. **The watch page**, read only until it has the Innertube API key and
   `visitorData` (the first ~64 KB of ~1.5 MB). It gets at most half the
   timeout.
2. **The Innertube player API**, which lists the caption tracks. It asks as the
   `VISIONOS` client first, then `ANDROID_VR`. Both need `visitorData` to get
   past YouTube's bot check. `ANDROID_VR` is refused far more often and is kept
   only as a fallback.
3. **The caption track**, in `json3` format, which carries word times.

Track choice: a manual track in the requested language, then an auto-generated
one, then any track whose code starts with it (`en` matches `en-GB`). Failing
all of those, it falls back to the first track in any language, so check
`LanguageCode` if the language matters.

## Channel Tools

These commands collect transcripts for whole channels into a SQLite database.
They're built to chug through a backlog a little at a time, as fast as YouTube
tolerates and no faster.

| Command            | What it does                                                           |
| ------------------ | ---------------------------------------------------------------------- |
| `channels`         | Records a channel's videos; with no arguments, refreshes every channel |
| `transcripts`      | Fetches one batch of transcripts, then exits                           |
| `chug`             | Runs until stopped: daily refresh plus a steady trickle of transcripts |
| `scripts/daily.sh` | One refresh and one batch, for cron or launchd                         |
| `viewer`           | Serves a local page for browsing and searching what's been collected   |
| `smoosh`           | Re-smooshes one stored transcript, to try the paragraph settings       |

Run any of them with `-h` for all flags.

### The Channel Database

All the channel tools use `-db channels.db`, a path relative to the current
directory, so run them from the same place, or pass the same `-db` each time.
Besides channels, videos and transcripts, the database keeps:

- the cooldown after a block (see [Staying unblocked](#staying-unblocked));
- which channels have had their whole video list read;
- failed transcript fetches, for backoff;
- `chug`'s daily count and last refresh time.

Transcripts are stored with their raw `lines`, word times included, and the
smooshed `text`. Videos are ordered newest first by `published_at`, which is
estimated from YouTube's relative time ("2 years ago") when a video is first
seen, so it can be off by weeks for older videos.

The database runs in SQLite's WAL mode, so the viewer can read while `chug`
writes. That adds `channels.db-wal` and `channels.db-shm` files beside it;
copy all three, or stop everything first, to back it up.

### Adding and Refreshing Channels

```bash
channels @somechannel                  # add a channel (handle, UCxxx ID or URL)
channels @one @two UCxxxxxxxxxxxxxxxx  # several at once
channels                               # refresh every channel in the database
```

A channel's first listing reads every page of its videos, about 30 videos a
page, pausing 5 to 8 seconds between pages (`-page-delay`, plus up to 3s), and
10 seconds between channels (`-channel-delay`). Later refreshes stop at the
first video already recorded, which usually means one or two requests per
channel. If a first listing is cut short, what was read is kept and the next
refresh reads the whole list again. A name works in place of a handle for
channels already in the database.

### Fetching Transcripts

```bash
transcripts                    # 10 transcripts, round-robin across all channels
transcripts -batch 50          # a bigger batch
transcripts "Dr Brad Stanfield"  # one channel only (name, handle, ID or URL)
```

Videos are taken newest first, round-robin across channels so each channel's
backlog moves. Fetches are `-delay` (20s) plus up to `-jitter` (10s) apart,
and each gets `-timeout` (90s). A video whose fetch fails, for example
because it has no captions, is retried after 2, 4 and 6 days, then skipped
for good. Failures caused by a block or by not reaching YouTube at all don't
count against the video.

### Running Unattended with chug

`chug` does everything in one long-running process, with no cron needed.
Start it in tmux or a terminal tab and leave it:

```bash
chug -logfile chug.log
```

| Flag                      | Default | Meaning                                            |
| ------------------------- | ------- | -------------------------------------------------- |
| `-daily`                  | 200     | Most transcript fetch attempts per local day       |
| `-delay`                  | 20s     | Base delay between transcript fetches              |
| `-jitter`                 | 10s     | Most random time added to `-delay`                 |
| `-refresh-every`          | 24h     | How often to refresh every channel's video list    |
| `-channel-delay`          | 10s     | Pause between channels while refreshing            |
| `-page-delay`             | 5s      | Pause between pages of a video list, plus up to 3s |
| `-cooldown`               | 24h     | After a block, how long to make no requests        |
| `-timeout`                | 90      | Seconds per video; the watch page gets half        |
| `-lang`                   | `en`    | Preferred transcript language                      |
| `-db`, `-log`, `-logfile` |         | As for the other commands; `-logfile` appends      |

Each time round, it does whichever applies first:

1. **A cooldown is running:** it sleeps until it ends, making no requests.
2. **A refresh is due:** it refreshes every channel. If YouTube can't be
   reached, it tries again in 15 minutes.
3. **The day's cap is reached:** it sleeps until a random time between
   midnight and 00:30. The cap counts attempts, failures included.
4. **Otherwise:** it fetches transcripts, round-robin, until the cap, a block
   or the next refresh. If YouTube can't be reached at all, as when a Mac
   wakes before its network is up, it pauses 5 minutes, and the attempt
   doesn't count.

With the backlog done, it settles into the daily refresh plus whatever is new.
All its state is in the database, so Ctrl-C is safe and a restart picks up
where it left off. It checks the clock at least once a minute, so time a
laptop spends asleep counts toward its waits.

At 200 a day, a backlog of 3,500 videos takes about 18 days.

### Daily Runs from cron

As an alternative to `chug`, [scripts/daily.sh](scripts/daily.sh) runs one
refresh and one batch of `BATCH` transcripts (default 100, about 40 to 50
minutes), appending to `daily.log` in the repo. It builds the commands into
`bin/` first, so it needs Go. Run it once a day, for example with this
crontab line:

```text
30 3 * * * /path/to/yt-transcript/scripts/daily.sh
```

### Browsing with viewer

`viewer` serves a local web page for reading what has been collected:

```bash
viewer                     # then open http://127.0.0.1:8080/
viewer -addr 127.0.0.1:9000 -db /path/to/channels.db
```

- **Channels:** each channel's progress (fetched, pending, failing, gave up),
  and the cooldown, today's count and the last refresh.
- **A channel:** its videos, newest first, filterable by state, with the
  error for each failing video.
- **A video:** the transcript in paragraphs. Each paragraph's timestamp links
  to that moment on YouTube.
- **Search:** finds a word or phrase in every transcript, ignoring case, and
  shows passages around the matches, each linked to its moment.

It only reads, and makes no requests to YouTube, so it is safe to leave open
while `chug` runs. It listens on 127.0.0.1 only, not your network. Paragraphs
are rebuilt from the stored lines each time, so they follow the current
paragraph rules even for transcripts fetched long ago.

### Exit Codes

`channels` and `transcripts` (and so `daily.sh`) exit with:

- **0** when everything worked;
- **1** when something failed for an ordinary reason: a video without
  captions, a channel page that timed out;
- **2** when YouTube blocked the network, or a cooldown from an earlier block
  is still running. Nothing more was sent.

`chug` only exits when stopped, with 0, or with 1 for a database error.

### Checking Progress

```bash
sqlite3 channels.db "
  SELECT c.name, COUNT(v.id) AS videos, COUNT(t.video_id) AS transcripts,
         COUNT(f.video_id) AS failed
  FROM channels c
  LEFT JOIN videos v ON v.channel_id = c.id
  LEFT JOIN transcripts t ON t.video_id = v.id
  LEFT JOIN transcript_failures f ON f.video_id = v.id AND t.video_id IS NULL
  GROUP BY c.id ORDER BY c.name;"

sqlite3 channels.db "SELECT * FROM fetch_state;"   # cooldown, daily counts, refresh time
sqlite3 channels.db "SELECT video_id, attempts, last_error FROM transcript_failures;"
```

## Staying Unblocked

YouTube blocks IP addresses that make too many automated requests. A block
covers the whole address, so every tool and browser behind it is affected,
and it can last more than a day. These tools are paced to avoid one and built
to stop at the first sign of one. The advice here is about the rest.

### What a Block Looks Like

- **HTTP 429** (Too Many Requests) from any request.
- **Google's "Sorry... your computer or network may be sending automated
  queries"** page.
- **"Sign in to confirm you're not a bot"** from every player client, when the
  watch page loaded fine. If the watch page failed, that refusal is just the
  missing `visitorData` and counts as a network problem, not a block.
- **In a browser:** the video plays but turning on CC shows nothing. Video and
  captions come from different Google services, so "YouTube works in my
  browser" doesn't mean captions will.

The library marks the first three by wrapping `ErrBlocked`. The channel tools
stop on it.

### How the Cooldown Works

When `channels`, `transcripts` or `chug` meets a block, it records a cooldown
in the database, ending `-cooldown` (24h) later. Until then, all three, and
`daily.sh`, make no requests at all: `channels` and `transcripts` exit 2 at
once, and `chug` sleeps. After it ends they try again. If the block is still
there, the first request meets it, and a new cooldown starts. So a
network that stays blocked costs only a few requests a day.

`yttranscript` and the library don't check the cooldown. It belongs to the
database, not to the network: it applies wherever the database is used.

### What to Do When Blocked

- **Let the cooldown run.** More requests make a block last longer. Don't
  retry from the same network that day.
- **Never add cookies or sign in.** Don't pair automated requests with your
  Google account (no `--cookies-from-browser`, no signed-in browser profile).
  An IP block passes; a flagged account is worse.
- **Don't route through a VPN, cloud VM or datacenter address.** Those are
  blocked on sight and make you look more like a bot.
- **Check the network by hand at most once a day:** a signed-out browser
  window, a video with captions, CC on.
- **Look for something else on the network fetching YouTube on a schedule**
  (another machine, a media server) if blocks keep coming back.
- **If blocks recur on a working network, slow down:** lower `-daily`, or raise
  `-delay` and `-jitter`.

### When to Clear the Cooldown

Clear it only when you're sure it doesn't apply:

- **You've moved to a different network** that isn't blocked. The cooldown
  belongs to the database, so it follows you.
- **It was a false alarm.** The log line that started it shows the error;
  check it before clearing.

```bash
sqlite3 channels.db "SELECT value FROM fetch_state WHERE key='blocked_until'"   # when it ends (UTC)
sqlite3 channels.db "DELETE FROM fetch_state WHERE key='blocked_until'"         # clear it
```

If anything reports a block right after you clear it, believe it this time.

### Choosing a Network

What we've seen, as of December 2026:

- **Mobile carrier lines** (phone hotspot, home internet over cellular) are the
  best bet. Many real users share each address, and Google is wary of
  blocking those.
- **A home broadband line** works until it's flagged, then can stay blocked
  for days.
- **Datacenter addresses** (cloud VMs, VPS, VPN exits) are blocked from the
  first request.

[Test_YT_Access.md](Test_YT_Access.md) is a step-by-step check of whether a
network can fetch captions, using about 10 requests.

## Library Usage

```go
package main

import (
    "errors"
    "fmt"
    "log"

    yttranscript "github.com/paulstuart/yt-transcript"
)

func main() {
    client := yttranscript.NewClient(30) // timeout in seconds, for the whole fetch

    result, err := client.FetchTranscript("dQw4w9WgXcQ",
        &yttranscript.TranscriptConfig{Lang: "en"})
    if errors.Is(err, yttranscript.ErrBlocked) {
        log.Fatal("YouTube is blocking this network; stop for today: ", err)
    }
    if err != nil {
        log.Fatal(err)
    }

    fmt.Println(result.Smooshed.Text)
}
```

### Library Functions

- `NewClient(timeoutSeconds int) *Client`: the timeout covers a whole fetch.
- `(*Client) FetchTranscript(videoID, config) (*TranscriptResult, error)`
  fetches and smooshes a transcript.
- `(*Client) FetchRawTranscript(videoID, config) (*TranscriptRaw, error)`
  fetches without smooshing.
- Fetch errors wrap `ErrBlocked` when YouTube is refusing the network (see
  [What a block looks like](#what-a-block-looks-like)). Stop fetching from
  that network when you see it.
- `IsNetworkError(err) bool` reports a failure to reach YouTube at all: no
  connection, a timeout. It says nothing about the video, so try again later.
- `ParseTranscript([]byte) (*TranscriptRaw, error)` reads a saved transcript in
  any format `-input` takes. Formats it recognizes but can't read return an
  error wrapping `ErrUnsupportedFormat`.
- `ProcessTranscript(*TranscriptRaw) (*Smooshed, error)` smooshes a transcript
  you already have.

`videoID` accepts a plain ID, a watch URL, a `youtu.be` URL or a Shorts URL. A
nil `config` means English. Track choice is as in
[How a fetch works](#how-a-fetch-works).

### Paragraphs

`ProcessTranscript` collapses all whitespace inside each segment, including
line breaks and non-breaking spaces, to single spaces. It joins the segments
into one text and then splits that text into paragraphs, wherever the segment
boundaries fall:

- at the sentence end (`.`, `?` or `!`, then any closing quote or bracket)
  closest to `ParagraphTarget` bytes (default 600);
- if no sentence end is in reach, at the segment boundary after the longest
  pause, if that pause is at least `ParagraphGap` seconds (default 2);
- otherwise at the segment boundary closest to `ParagraphTarget`.

YouTube's cue durations overlap, so pauses are estimated. When both segments
have word times, the pause is the gap after the previous segment's last word,
less the time that word takes to say at the transcript's median rate.
Otherwise it is the start-to-start gap, less the time the previous segment's
text takes to say. No paragraph is longer than `ParagraphMax` bytes
(default 1200) unless a single word is, and text shorter than that is not
split. Each index offset points at its segment's first word.

## Testing

```bash
go test -short ./...   # unit tests only; no network
go test ./...          # also runs integration tests against YouTube
```

The integration tests make real requests from your network. Leave them out
on a network that's blocked or that you're nursing back.

## License

See LICENSE.
