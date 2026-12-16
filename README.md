# yt-transcript

A Go library and CLI for fetching YouTube transcripts as readable text.

YouTube returns transcripts as short caption segments, which are awkward to
work with as a document. This package fetches a video's captions and joins
them into "smooshed" text with paragraph breaks, plus an index that maps
positions in the text back to timestamps in the video. It has its own
Innertube fetcher and no third-party dependency for fetching.

See [docs/GOAL.md](docs/GOAL.md) for the wider pipeline this is step one of.

## Installation

```bash
go install github.com/paulstuart/yt-transcript/cmd/yttranscript@latest
```

As a library:

```bash
go get github.com/paulstuart/yt-transcript
```

## yttranscript: one video

Writes JSON to stdout (or to `-filename`). Errors go to stderr.

```bash
yttranscript -video dQw4w9WgXcQ                      # smooshed text, metadata, index
yttranscript -video "https://youtu.be/dQw4w9WgXcQ"   # URLs work too
yttranscript -video dQw4w9WgXcQ -lang es             # another language
yttranscript -video dQw4w9WgXcQ -raw                 # raw caption segments
yttranscript -input saved.xml                        # smoosh a saved transcript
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
apply only to `-video`.

Set `YTT_DEBUG=1` to dump HTTP requests and responses to stderr.

### Output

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
`{ "text", "start" }` with each word's start time in seconds.

## Channel tools

Two more commands collect transcripts for whole channels into a SQLite
database (`channels.db` by default). Both are built to chug through a backlog
a little at a time without getting the network blocked. Run either with `-h`
for all flags.

```bash
go run ./cmd/channels @somechannel      # add a channel: record its videos
go run ./cmd/channels                   # refresh every channel in the database
go run ./cmd/transcripts                # fetch transcripts, round-robin across channels
go run ./cmd/transcripts @somechannel   # or for one channel
```

### Video lists

`channels` takes channel IDs (`UCxxx`), handles (`@name`) or URLs. A
channel's first listing reads every page of its videos, pausing about 5 to 8
seconds between pages. Later refreshes stop at the first video already
recorded, which usually means one request per channel. If the first listing
is cut short, what was read is kept and the next run reads the whole list
again.

### Transcripts

`transcripts` fetches `-batch` transcripts per run (default 10), newest first,
taking them round-robin from each channel's backlog so every channel makes
progress. It waits `-delay` (default 20s) plus up to `-jitter` (default 10s)
between fetches. A video whose fetch fails, such as one without captions, is
retried after 2, 4 and 6 days, then skipped.

### Blocks and the cooldown

On HTTP 429, Google's "Sorry..." page or the bot check, either command stops
at once, exits 2, and starts a cooldown (`-cooldown`, default 24h) stored in
the database. Until it ends, both commands exit 2 without making any
requests. More requests only make a block last longer.

### Running unattended with chug

`chug` does both jobs in one long-running process, with no cron needed:

```bash
go run ./cmd/channels @somechannel      # add channels first
go run ./cmd/chug -logfile chug.log     # then leave it running, in tmux or a terminal
```

It refreshes every channel's video list once a day (`-refresh-every`), and
fetches transcripts round-robin across channels, 20 to 30s apart, up to
`-daily` a day (default 200, counted by local date). At the cap it sleeps
until shortly after midnight. After a block it sleeps through the cooldown
and carries on. If YouTube can't be reached at all, as when the Mac wakes
before its network is up, it pauses 5 minutes without blaming the video.
Progress lives in the database, so Ctrl-C is safe and a restart picks up
where it left off. It checks the clock at least once a minute, so time the
Mac spends asleep counts.

### Daily runs from cron

As an alternative to `chug`, [scripts/daily.sh](scripts/daily.sh) does both steps: it refreshes every
channel, then fetches up to `BATCH` transcripts (default 100, about 40 to 50
minutes). It appends to `daily.log`. Run it once a day from cron or launchd,
for example with this crontab line:

```
30 3 * * * /path/to/yt-transcript/scripts/daily.sh
```

It only gets anywhere from a network YouTube isn't blocking.

## Library usage

```go
package main

import (
	"fmt"
	"log"

	yttranscript "github.com/paulstuart/yt-transcript"
)

func main() {
	client := yttranscript.NewClient(10) // timeout in seconds

	result, err := client.FetchTranscript("dQw4w9WgXcQ",
		&yttranscript.TranscriptConfig{Lang: "en"})
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println(result.Smooshed.Text)
}
```

- `NewClient(timeoutSeconds int) *Client`
- `(*Client) FetchTranscript(videoID, config) (*TranscriptResult, error)`
  fetches and smooshes a transcript.
- `(*Client) FetchRawTranscript(videoID, config) (*TranscriptRaw, error)`
  fetches without smooshing.
- Fetch errors wrap `ErrBlocked` when YouTube is refusing the network: HTTP
  429, Google's "Sorry..." page, or every player client getting the bot
  check. Stop fetching from that network when you see it.
- `ParseTranscript([]byte) (*TranscriptRaw, error)` reads a saved transcript in
  any format `-input` takes. Formats it recognizes but can't read return an
  error wrapping `ErrUnsupportedFormat`.
- `ProcessTranscript(*TranscriptRaw) (*Smooshed, error)` smooshes a transcript
  you already have.

`videoID` accepts a plain ID, a watch URL, a `youtu.be` URL or a Shorts URL. A nil `config`
means English. When several tracks match, a manual track is preferred over an
auto-generated one.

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
go test -short ./...   # unit tests only
go test ./...          # also runs integration tests against YouTube
```

## License

See LICENSE.
