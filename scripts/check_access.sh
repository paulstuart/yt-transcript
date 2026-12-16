#!/usr/bin/env bash
# Steps 2, 4 and 5 of Test_YT_Access.md in one go: show the route, run our
# fetcher, then save json3 and srv3 with yt-dlp. Stops at the first 429.
# About 3 requests for yttranscript and 10 for yt-dlp.
#
# Usage: scripts/check_access.sh [VIDEO_ID]       (default msh1mcQhMTQ)
#
# Environment:
#   YTT     yttranscript binary   (default ~/tmp/ytdlp/yttranscript)
#   YTDLP   yt-dlp command        (default yt-dlp; for a git clone use
#           "python3 /path/to/yt-dlp/yt_dlp/__main__.py")
#   OUT     output folder         (default ~/tmp/captions)

V=${1:-msh1mcQhMTQ}
YTT=${YTT:-$HOME/tmp/ytdlp/yttranscript}
YTDLP=${YTDLP:-yt-dlp}
OUT=${OUT:-$HOME/tmp/captions}

mkdir -p "$OUT" && cd "$OUT" || exit 1

echo "--- route (should NOT be your home router) ---"
if command -v ip >/dev/null; then
  ip route get 1.1.1.1
else
  route -n get 1.1.1.1 | grep -E 'gateway|interface'
fi

echo "--- yttranscript ---"
YTT_DEBUG=1 "$YTT" -video "$V" -raw -timeout 90 > "$V.raw.json" 2> fetch-debug.log
rc=$?
echo "yttranscript: exit=$rc"
grep '^Error' fetch-debug.log
if [ $rc -eq 0 ]; then
  jq -c '{Language, IsGenerated, lines: (.Lines|length), words: ([.Lines[].words // [] | length] | add)}' "$V.raw.json"
fi

if grep -q 'HTTP 429' fetch-debug.log; then
  echo "429 from yttranscript: stopping, skipping yt-dlp"
  exit 1
fi

ytrun() { # $1 = sub format
  # $YTDLP is left unquoted so a "python3 path" command splits into words.
  $YTDLP -v --skip-download --write-auto-subs --write-subs --sub-langs en \
    --sub-format "$1" -o "%(id)s.%(ext)s" \
    "https://www.youtube.com/watch?v=$V" > "ytdlp-$1.out" 2> "ytdlp-$1.log"
  local r=$?
  echo "yt-dlp $1: exit=$r"
  grep -hE "not a bot|HTTP Error|Writing video subtitles|ERROR" "ytdlp-$1.out" "ytdlp-$1.log" | head -5
  return $r
}

echo "--- yt-dlp ---"
sleep 15 && ytrun json3 && sleep 15 && ytrun srv3
ls -la "$OUT"
