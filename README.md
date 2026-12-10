<h1 align="center">lazzerex-harness-agent</h1>

<p align="center">
  <strong>A small coding agent harness in Go, built around explicit human approval.</strong><br />
  No agent frameworks. The model proposes; you review diffs and approve every write, edit, and command.
</p>

<p align="center">
  <a href="https://github.com/lazzerex/lazzerex-harness-agent/actions/workflows/ci.yml"><img src="https://github.com/lazzerex/lazzerex-harness-agent/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <img src="https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white" alt="Go 1.27" />
  <img src="https://img.shields.io/badge/Gemini-API-8E75B2?logo=googlegemini&logoColor=white" alt="Gemini API" />
  <img src="https://img.shields.io/badge/Bubble%20Tea-v2-FF5F87?logo=gnubash&logoColor=white" alt="Bubble Tea v2" />
  <img src="https://img.shields.io/badge/Lip%20Gloss-v2-F25D94" alt="Lip Gloss v2" />
  <img src="https://img.shields.io/badge/Glamour-v2-7D56F4" alt="Glamour v2" />
  <img src="https://img.shields.io/badge/Platform-Linux-FCC624?logo=linux&logoColor=black" alt="Linux" />
  <img src="https://img.shields.io/badge/Sandbox-bwrap%20%7C%20Landlock-2EA44F?logo=linux&logoColor=white" alt="Sandbox: bwrap | Landlock" />
  <img src="https://img.shields.io/badge/Docker-ready-2496ED?logo=docker&logoColor=white" alt="Docker" />
  <img src="https://img.shields.io/badge/License-MIT-green" alt="License: MIT" />
</p>

<p align="center">
  <a href="#architecture">Architecture</a> ·
  <a href="#tools">Tools</a> ·
  <a href="#commands">Commands</a> ·
  <a href="#running">Running</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="#security">Security</a> ·
  <a href="#testing">Testing</a> ·
  <a href="#benchmarks">Benchmarks</a>
</p>

---

`lazzerex-harness-agent` is a terminal coding agent written in Go against a
provider-agnostic `internal/llm` layer backed by the official Gemini SDK
(`google.golang.org/genai`), with an inline terminal UI built on the Charm v2
stack (`charm.land/bubbletea/v2`, `charm.land/bubbles/v2`,
`charm.land/lipgloss/v2`, `charm.land/glamour/v2`). It exists to make the
mechanics of a coding-agent harness visible and small enough to read in one
sitting: the turn loop, live token streaming, function calling, workspace
confinement, Linux command sandboxing, diff previews, approval gates, JSONL
session traces, and an automated evaluation harness.

Everything runs sequentially with a single working directory (`./workspace` by
default). Read-only inspection tools run automatically; any tool that modifies
files or runs a shell command prints a framed proposal and waits for
confirmation before executing.

## Architecture

```text
User prompt (persistent inline Bubble Tea v2 app: multi-line composer, / menu, history)
  -> Agent turn loop (bounded by AGENT_MAX_STEPS, auto-pruned context budget, EventSink)
       -> llm.Provider streaming call (Gemini pool rotation + 429/503 retries, Esc/Ctrl+C cancels)
       -> text deltas -> live preview above locked composer -> Glamour v2 markdown in scrollback
       -> tool calls:
            auto tools (list_dir, read_file, glob_files, search_files, read_output)
              -> execute inside os.OpenRoot confinement (large outputs shunted by ID)
            mutating tools (write_file, edit_file, run_command; blocked in /mode plan)
              -> render exact diff / sandboxed command proposal inline
              -> flush buffered input, single-key approval ([y] allow, [a] session, [N/Esc/Enter] deny)
              -> denied -> return denial text to model
              -> approved -> checkpoint / verify snapshot, execute, print compact tool block
       -> record redacted JSONL trace events and repeat
```

Tool errors do not crash the process. They are returned to the model as plain
`ERROR: ...` strings so it can adjust or report the failure.

## Repository layout

```text
main.go                  CLI entrypoint: sandbox helper, config, provider, tracer, chat loop
internal/
  agent/
    agent.go             turn loop, /compact, token accounting, trace hooks
    events.go            UI-agnostic EventSink interface and plain non-TTY fallback sink
    tui.go               persistent inline Bubble Tea v2 adapter for interactive TTY sessions
    stream.go            live sanitized word-wrapping stream printer with split-secret holdback
    cli.go               interactive/plain session router and slash commands
    context.go           real usage tracking, stale tool-output pruning, workspace context
    dispatch.go          tool dispatch, approval gates, output shunting, trace logging
    policy.go            ask/plan permission modes and session command allow-rules
    checkpoints.go       in-memory pre-edit file snapshots for /undo
  config/
    config.go            env loading and allowlisted .env parser
  llm/
    types.go             provider-neutral message/tool/stream types, model pool, redaction
    client.go            Gemini SDK adapter, GenerateContentStream, 429/503 pool rotation
    convert.go           provider-neutral to/from Gemini SDK message and schema translation
  sandbox/
    sandbox.go           path validation, symlink checks, os.OpenRoot confinement
    exec_linux.go        Bubblewrap (bwrap) and pure-Go Landlock LSM command sandboxing
  tools/
    files.go             list_dir, sliced line-numbered read_file, atomic write_file, snapshots
    edit.go              exact single-match edit_file with snapshot verification
    search.go            glob_files, bounded recursive search_files, and /tree summary
    command.go           sandboxed sh -c runner, 30s process-group timeout, env scrubbing
    shunt.go             in-memory large output store and read_output slicer
    schemas.go           provider-neutral llm.ToolDef declarations and read-only filter
  trace/
    trace.go             0o600 redacted JSONL session recorder and security validators
    store.go             validated session loader and lightweight session list scanner
  ui/
    app.go               persistent inline Bubble Tea v2 state machine (idle, running, cancellation)
    app_approval.go      inline safety-critical approval prompt with input-flush arming guard
    app_picker.go        inline arrow-key /model selector inside the persistent Bubble Tea app
    app_view.go          inline view renderer and bounded shutdown runner
    composer.go          Bubble Tea v2 inline multi-line input composer, paste, editing, / menu
    markdown.go          Glamour v2 ANSI-16 markdown renderer with verbatim fenced code blocks
    transcript.go        user/assistant turn, compact tool-call block, notice, and error formatters
    theme.go             TTY-aware ANSI-16 theme, Unicode boxes, status bar, OSC/ANSI sanitization
    wrap.go              grapheme-safe word wrapper with hyphenated forced mid-word breaks
    diff.go              bounded LCS line-numbered unified diff
    spinner.go           Braille thinking/command spinner for plain TTY fallback
    approval.go          non-TTY y/n and y/n/a prompts defaulting to N
    picker.go            model picker formatter and standalone raw-TTY selector
    prompt.go            slash command matching, display-width helpers, non-TTY fallback
eval/
  suite.go               isolated temp-dir evaluation runner and scorecard formatter
  tasks.go               6 benchmark and safety fixture tasks with offline mock providers
  eval_test.go           offline CI eval test and opt-in live Gemini eval test
Makefile                 build, test, race, bench, fmt, vet, check, run targets
Dockerfile               multi-stage Debian container for non-Linux hosts
.env.example             placeholder configuration template
```

## Tools

| Tool | Approval | Scope and limits |
|---|---|---|
| `list_dir` | auto | One level deep, marks directories with `/`, hides `.git` and `.env*`, max 200 entries |
| `read_file` | auto | Line-numbered regular text files (`start_line`/`end_line` slicing, default cap 400 lines / 100 KB), rejects binary files and FIFOs |
| `glob_files` | auto | Recursive glob matching (`*`, `?`, `**`) inside `os.Root`, skips symlinks, `.git`, and `.env*`, max 200 paths |
| `search_files` | auto | Case-insensitive recursive substring search, skips symlinks/binary/forbidden files, max 100 matches / 16 KB (shunts large output) |
| `read_output` | auto | Reads line-numbered slices from previously shunted large tool output by ID (`out-1`) |
| `write_file` | ask `y/n` | Atomic temp-file rename inside `os.Root` with `/undo` checkpoint; blocked in `/mode plan` |
| `edit_file` | ask `y/n` | Exact single-match search-and-replace with diff preview, snapshot check, and `/undo` checkpoint; blocked in `/mode plan` |
| `run_command` | ask `y/n/a` | Runs via `sh -c` in `AGENT_WORKDIR` inside `bwrap`/Landlock sandbox, 30s timeout, `a` allows exact non-risky command for session; blocked in `/mode plan` |

## Commands

| Command | Action |
|---|---|
| `/help` | Show commands and tools |
| `/status` | Show active model, mode, sandbox backend, workdir, turns, tool calls, token usage, and session ID |
| `/mode [ask\|plan]` | Switch between interactive approval mode (`ask`) and read-only planning mode (`plan`) |
| `/model [#\|name\|next]` | Open interactive arrow-key model picker on TTY, or switch by number/name/next |
| `/compact` | Ask Gemini to summarize conversation history to free context |
| `/sessions` | List recent recorded JSONL sessions with message counts and prompt previews |
| `/resume <id>` | Reload conversation history and session counters from a recorded JSONL trace |
| `/undo` | Revert the last approved file write or edit |
| `/tree` | Show a bounded directory tree of `AGENT_WORKDIR` (depth 3, max 100 entries) |
| `/clear`, `/reset` | Clear conversation history and counters |
| `/exit`, `/quit` | Exit |

In an interactive terminal, the app runs in inline mode (`AltScreen: false`),
preserving native terminal scrollback, mouse selection, and copy-paste. The
multi-line composer soft-wraps long lines and grows up to 8 visible rows
(scrolling internally for longer drafts), handles bracketed multi-line paste
without submitting, and supports standard editing keys (`Home`/`End`,
`Ctrl+A`/`E`, `Ctrl+W`, `Ctrl+U`, `Ctrl+K`) and Unicode/IME input. Press
`Enter` to send, `Ctrl+J` / `Alt+Enter` / `Shift+Enter` to insert a newline,
and `/` for live filtered command suggestions (`Tab` completes, `Up`/`Down`
selects or browses deduplicated session history). While the agent works, the
locked composer and live spinner stay visible and `Esc` or `Ctrl+C` cancels the
active turn; idle `Ctrl+C` clears a draft (or exits on a second press when
empty) and `Ctrl+D` exits immediately. Approvals and `/model` selection render
inline with input flushing and strict default-deny (`y` allows once, `a` allows
non-risky commands for the session, `n`/`Esc`/`Enter` denies). Non-TTY stdin,
`TERM=dumb`, and `NO_COLOR` automatically fall back to plain ANSI-free output.

## Running

Prerequisites: Go 1.27+ (matching `go.mod`), Linux, and a Gemini API key from
[Google AI Studio](https://aistudio.google.com/apikey).

Copy the environment template and set `GEMINI_API_KEY` and `GEMINI_MODELS` (comma-separated Gemini model IDs; the first is active and the rest are used for automatic rotation on rate limits):

```bash
cp .env.example .env
chmod 600 .env
```

Example `.env`:

```dotenv
GEMINI_API_KEY=your-api-key
GEMINI_MODELS=your-first-model,your-fallback-model
```

Or export them in your shell (shell environment variables override `.env`):

```bash
export GEMINI_API_KEY="your-api-key"
export GEMINI_MODELS="your-first-model,your-fallback-model"
```

Start the CLI:

```bash
make run
```

On non-Linux hosts (macOS / Windows), run with Docker:

```bash
docker build -t lazzerex-harness-agent .
docker run --rm -it \
  -e GEMINI_API_KEY="$GEMINI_API_KEY" \
  -e GEMINI_MODELS="$GEMINI_MODELS" \
  -v "$PWD/workspace:/workspace" \
  lazzerex-harness-agent
```

Expected startup output:

```text
╭─ lazzerex-harness ─────────────────────────────────────────────────────╮
│ model     <model>                                                      │
│ workdir   ./workspace                                                  │
│ steps     15  ·  sandbox: bwrap  ·  mode: ask                          │
│ commands: /help  /model  /mode  /sessions  /undo  /compact  /exit      │
╰────────────────────────────────────────────────────────────────────────╯
────────────────────────────────────────────────────────────────────────────────
❯ Message…
────────────────────────────────────────────────────────────────────────────────
ask · <model> · ./workspace · 0 turns · ~0 tok  bwrap · Enter send · Ctrl+J newline · /help
```

## Configuration

| Variable | Required | Default | Meaning |
|---|---|---|---|
| `GEMINI_API_KEY` | yes | none | Gemini API key |
| `GEMINI_MODELS` | yes | none | Comma-separated list of Gemini model IDs (first is active; remaining models rotate automatically on `429`/`503`) |
| `AGENT_WORKDIR` | no | `./workspace` | Working directory for file tools and commands |
| `AGENT_MAX_STEPS` | no | `15` | Max agent loop iterations per request |
| `AGENT_MAX_CONTEXT_TOKENS` | no | `64000` | Prompt token budget before auto-pruning stale tool outputs |
| `AGENT_SANDBOX` | no | `auto` | Linux command sandbox backend (`auto`, `bwrap`, `landlock`, or `off`) |
| `AGENT_TRACE_DIR` | no | `~/.local/state/lazzerex-harness/sessions` | Directory for `0o600` JSONL session traces (set to `off` to disable) |
| `NO_COLOR` | no | unset | Set to any non-empty value to disable ANSI colors |

The startup `.env` loader accepts regular files up to 64 KB (rejecting symlinks),
reads only the allowlisted application keys above, and never mutates the process
environment. Model names are validated against a strict `[A-Za-z0-9._-]`
allowlist (max 128 chars, no `..`).

## Security

- **Linux command sandbox (`bwrap` / Landlock).** Under `AGENT_SANDBOX=auto`
  (default), `run_command` runs inside Bubblewrap (`--unshare-all`, read-only
  system directories, private `/tmp`, read-write `AGENT_WORKDIR`, masked `.env*`)
  or falls back to pure-Go Landlock LSM. If neither is available, startup prints
  a warning and proposals show `[sandbox: off]`. Always review the exact command
  text before approving.
- **File confinement.** File tools resolve paths through `internal/sandbox` and
  open them via Go `os.OpenRoot`, rejecting absolute paths, `..` escapes,
  escaping or dangling symlinks, FIFOs/devices, `.git`, and `.env` / `.env.*`.
- **Proposal integrity.** `write_file` and `edit_file` record a snapshot of the
  target file when rendering the diff and refuse to write if the file changed
  while waiting for approval. Writes use temp-file creation and atomic rename.
- **Terminal, secret, and trace handling.** Untrusted strings in proposals,
  diffs, streamed replies, and errors have control characters (`ESC`, `CR`,
  C0/C1) escaped before printing. `run_command` strips sensitive environment
  variables (`*_KEY`, `*_TOKEN`, `*_SECRET`, `*_PASSWORD`, `*_CREDENTIAL*`,
  `DATABASE_URL`) before spawning the shell. `GEMINI_API_KEY` is redacted from
  errors, streamed output (including across chunk boundaries), and JSONL trace
  files. Session trace directories are created `0o700`, files `0o600` inside
  `os.OpenRoot`, and `/resume <id>` enforces a strict `[A-Za-z0-9-]` allowlist.
- **Free-tier privacy.** On the Gemini API free tier, Google may review prompts
  and responses and use them to improve its products. Do not send private data
  or real secrets on the free tier.

## Testing

Run formatting, vet, build, and race-enabled unit tests (including the offline
evaluation suite):

```bash
make check
```

Run the evaluation scorecard offline (deterministic mock providers, no network):

```bash
go test -v -count=1 ./eval/...
```

Run the opt-in live evaluation scorecard against your configured `.env` Gemini
model pool:

```bash
LAZZEREX_LIVE_EVAL=1 go test -v -count=1 -timeout=5m -run TestLiveEvalSuite ./eval/...
```

## Benchmarks

Run the offline harness benchmarks (3 passes with allocation stats):

```bash
make bench
```

Measured on `2026-12-09` (`linux/amd64`, Go `1.27.0`, Intel Core i5-7200U @ 2.50GHz, 2 cores).
Numbers measure local harness overhead only and exclude Gemini API network latency:

| Benchmark | Workload | Median | 3-run range | Memory | Allocs |
|---|---|---:|---:|---:|---:|
| `BenchmarkMatchSlashCommands` | `/` prefix match + ghost suffix | 292 ns/op | 289-295 ns | 48 B/op | 1 |
| `BenchmarkTraceRecord` | Redacted JSONL trace event append | 6.69 us/op | 6.14-6.81 us | 1.0 KB/op | 7 |
| `BenchmarkResolvePath` | Nested relative path + symlink check | 27.7 us/op | 24.7-29.8 us | 3.3 KB/op | 40 |
| `BenchmarkReadFile10KB` | 10 KB file read via `os.OpenRoot` + binary check | 68.9 us/op | 68.8-69.6 us | 38.1 KB/op | 55 |
| `BenchmarkAgentTurnMockedTools` | Full streamed turn (`list_dir` + `read_file` + reply, mocked provider) | 356.8 us/op | 344.8-366.1 us | 35.2 KB/op | 341 |
| `BenchmarkWriteFileAtomic10KB` | 10 KB atomic temp-file + `Rename` via `os.OpenRoot` | 460.3 us/op | 445.5-580.9 us | 3.4 KB/op | 52 |
| `BenchmarkFormatUnifiedDiff200Lines` | 200-line LCS numbered diff (3 edits) | 518.2 us/op | 517.2-530.0 us | 245 KB/op | 1,068 |
| `BenchmarkSearchFiles50Files` | Recursive search across 50 files (~150 KB total) | 2.79 ms/op | 2.74-2.82 ms | 629 KB/op | 1,826 |
