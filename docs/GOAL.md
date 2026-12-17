# Project Goal

The overarching goal is to gather lessons and information shared in video format, condense them to text, summarize them, and index the whole as a kind of personal meta-TL;DR knowledge base.

Many channels contain a wealth of information that one simply doesn't have the time to watch in full. So instead:

- Identify all the videos of each channel of interest
- Gather their transcripts
- Condense each individually for concise readability
- Index the whole — transcripts, summaries, and keywords — to provide a high-level view across all channels: basically a personal assistant for managing information of interest

## Philosophy

Follow the Unix philosophy wherever possible: each unit of functionality should be simple, robust, and easy to reason about. Composing small, single-focused command-line tools into a data pipeline is how you build a powerful and maintainable workflow.

Each part of the pipeline was planned to live in its own repo. Steps 1 and 2
ended up together in this repo, as separate commands, because they share the
fetcher and the database.

## Pipeline Overview

This repo (`yt-transcript`) handles steps 1 and 2: fetching transcripts, for
single videos and for whole channels. Steps 3 to 5 are planned as their own
repos.

| Step | Where | Purpose | Status |
| --- | --- | --- | --- |
| 1 | `yt-transcript` (this repo) | Fetch transcript from a single video | Working |
| 2 | `yt-transcript` (this repo) | Vacuum all videos from a channel into the transcript store | Working |
| 3 | `yt-digest` | Summarize, keyword-index, and store transcripts in SQLite | Planned |
| 4 | `yt-ui` | Browser UI for searching and browsing the digest | Started: `viewer` here |
| 5 | `yt-agent` | Meta agent: personal assistant over the full knowledge base | Planned |

## Sub-Projects

### 1. yt-transcript (this repo) — Status: Working

Fetches a transcript from a single YouTube video by ID or URL. Outputs raw timed segments or a processed "smooshed" text block, with per-word times for auto-generated tracks. Pure Go, no external dependencies for fetching.

### 2. Channel Vacuum (this repo) — Status: Working

Records all videos of the channels of interest and captures each one's transcript into a SQLite store, a little at a time and without getting the network blocked. Built as the `channels`, `transcripts` and `chug` commands; `chug` runs unattended on its own daily schedule.

See: [Channel Tools](../README.md#channel-tools) in the README.

### 3. yt-digest — Transcript Digester

Stores all transcripts with associated metadata, generates summaries and keywords for each, and loads everything into a SQLite database with FTS and vector embeddings for further analysis.

See: [PLAN_transcript_digester.md](PLAN_transcript_digester.md)

### 4. yt-ui — Digester UI

A browser-based interface for the digester database. Supports full-text search, filtering by channel, topic, and date, and reading individual summaries or full transcripts.

The `viewer` command in this repo is a first step: it browses and searches the transcripts, without summaries or topics.

See: [PLAN_digester_ui.md](PLAN_digester_ui.md)

### 5. yt-agent — Meta Agent

Analyzes all captured content and acts as a personal assistant — surfacing only what the user should be paying attention to, generating personalized digests, and answering questions across the full knowledge base.

See: [PLAN_meta_agent.md](PLAN_meta_agent.md)

## Prior Art

This goal was the original intent of `github.com/paulstuart/healthweb`, which became too unwieldy. This pipeline approach is the restart, designed to stay focused and composable.
