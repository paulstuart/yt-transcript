#!/usr/bin/env bash
# One unattended pass: refresh every channel's video list, then fetch up to
# BATCH transcripts round-robin across channels. Safe to run from cron or
# launchd: after a block, both steps make no requests until the cooldown
# (24h by default) ends.
#
# Usage: scripts/daily.sh            (from anywhere)
#
# Environment:
#   BATCH   transcripts per run   (default 100, about 40 to 50 minutes)
#   DB      database              (default channels.db in the repo)
#   LOG     log file, appended    (default daily.log in the repo)

cd "$(dirname "$0")/.." || exit 1
# cron and launchd start with a bare PATH; add the usual homes of go.
export PATH="$PATH:/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin:$HOME/go/bin"
BATCH=${BATCH:-100}
DB=${DB:-channels.db}
LOG=${LOG:-daily.log}

mkdir -p bin
go build -o bin/channels ./cmd/channels &&
  go build -o bin/transcripts ./cmd/transcripts || exit 1

echo "--- $(date '+%Y-%m-%d %H:%M:%S') daily run ---" >> "$LOG"

bin/channels -db "$DB" -logfile "$LOG"
rc=$?
if [ $rc -eq 2 ]; then
  exit 2 # blocked, or cooling down: no transcripts either
fi

bin/transcripts -db "$DB" -logfile "$LOG" -batch "$BATCH"
