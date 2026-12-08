<h1 align="center">lazzerex-harness-agent</h1>

<p align="center">
  <strong>A small coding agent harness in Go, built around explicit human approval.</strong><br />
  No agent frameworks. The model proposes; you review diffs and approve every write, edit, and command.
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white" alt="Go 1.27" />
  <img src="https://img.shields.io/badge/Gemini-API-8E75B2?logo=googlegemini&logoColor=white" alt="Gemini API" />
  <img src="https://img.shields.io/badge/Platform-Linux-FCC624?logo=linux&logoColor=black" alt="Linux" />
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

`lazzerex-harness-agent` is a terminal coding agent written in Go against the
official Gemini SDK (`google.golang.org/genai`). It exists to make the mechanics
of a coding-agent harness visible and small enough to read in one sitting: the
turn loop, function calling, workspace confinement, diff previews, and approval
gates.

Everything runs sequentially with a single working directory (`./workspace` by
default). Read-only inspection tools run automatically; any tool that modifies
files or runs a shell command prints a framed proposal and waits for `y/n`
confirmation before executing.

## Architecture

```text
User prompt (interactive TTY with / autocomplete)
  -> Agent turn loop (bounded by AGENT_MAX_STEPS)
       -> Gemini API (429 / 503 backoff retry, Ctrl+C cancels turn)
       -> no tool calls -> render terminal Markdown reply
       -> tool calls:
            auto tools (list_dir, read_file, search_files)
              -> execute inside os.OpenRoot confinement
            side-effect tools (write_file, edit_file, run_command)
              -> print framed diff / command proposal
              -> prompt Allow? [y/N]
              -> denied -> return denial text to model
              -> approved -> verify file snapshot, execute, return plain text
       -> append tool responses to in-memory history and repeat
```

Tool errors do not crash the process. They are returned to the model as plain
`ERROR: ...` strings so it can adjust or report the failure.

## Repository layout

```text
main.go                  CLI entrypoint: config, client, banner, chat loop
internal/
  agent/
    agent.go             turn loop, tool dispatch, /compact, token estimate
    cli.go               interactive session loop and slash commands
  config/
    config.go            env loading and allowlisted .env parser
  llm/
    client.go            Gemini SDK wrapper, 429/503 retries, secret redaction
  sandbox/
    sandbox.go           path validation, symlink checks, os.OpenRoot confinement
  tools/
    files.go             list_dir, read_file, atomic write_file, edit_file, snapshots
    search.go            bounded recursive search_files and /tree summary
    command.go           sh -c runner, 30s process-group timeout, env scrubbing
    schemas.go           Gemini function declarations for the 6 tools
  ui/
    theme.go             TTY-aware ANSI theme, Unicode boxes, terminal sanitization
    diff.go              bounded LCS line-numbered unified diff
    markdown.go          terminal Markdown renderer for replies
    spinner.go           Braille thinking/command spinner on TTY
    approval.go          y/n prompt defaulting to N
    prompt.go            raw-TTY line editor with live / suggestions and history
.env.example             placeholder configuration template
```

## Tools

| Tool | Approval | Scope and limits |
|---|---|---|
| `list_dir` | auto | One level deep, marks directories with `/`, hides `.git` and `.env*`, max 200 entries |
| `read_file` | auto | Regular text files only, max 100 KB, rejects binary files (NUL byte) and FIFOs |
| `search_files` | auto | Case-insensitive recursive substring search, skips symlinks/binary/forbidden files, max 100 matches / 16 KB |
| `write_file` | ask `y/n` | Atomic temp-file rename inside `os.Root`; previews 40 lines for new files or line-numbered diff for overwrites |
| `edit_file` | ask `y/n` | Exact single-match search-and-replace with line-numbered diff preview and atomic write |
| `run_command` | ask `y/n` | Runs via `sh -c` in `AGENT_WORKDIR`, 30s process-group timeout, merged stdout/stderr capped at 10 KB |

## Commands

| Command | Action |
|---|---|
| `/help` | Show commands and tools |
| `/status` | Show active model, mode, sandbox backend, workdir, turns, tool calls, and token usage |
| `/mode [ask\|plan]` | Switch between interactive approval mode (`ask`) and read-only planning mode (`plan`) |
| `/model [#\|name\|next]` | Open interactive arrow-key model picker on TTY, or switch by number/name/next |
| `/compact` | Ask Gemini to summarize in-memory history to free context |
| `/undo` | Revert the last approved file write or edit |
| `/tree` | Show a bounded directory tree of `AGENT_WORKDIR` (depth 3, max 100 entries) |
| `/clear`, `/reset` | Clear in-memory conversation history and counters |
| `/exit`, `/quit` | Exit |

In an interactive terminal, typing `/` opens live command suggestions (`Tab` or
`Right` completes, `Up`/`Down` selects or navigates prompt history). Pressing
`Ctrl+C` while a request or command is running cancels the current turn without
exiting the CLI.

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
go run .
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
│ commands: /help  /status  /mode  /model  /compact  /undo  /tree  /exit │
╰────────────────────────────────────────────────────────────────────────╯

./workspace · <model> · 0 turns · ~0 tok
❯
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
- **Terminal and secret handling.** Untrusted strings in proposals, diffs,
  replies, and errors have control characters (`ESC`, `CR`, C0/C1) escaped before
  printing. `run_command` strips sensitive environment variables (`*_KEY`,
  `*_TOKEN`, `*_SECRET`, `*_PASSWORD`, `*_CREDENTIAL*`, `DATABASE_URL`) before
  spawning the shell, and `GEMINI_API_KEY` is redacted from errors and output.
- **Free-tier privacy.** On the Gemini API free tier, Google may review prompts
  and responses and use them to improve its products. Do not send private data
  or real secrets on the free tier.

## Testing

```bash
go build ./...
go vet ./...
go test -race ./...
gofmt -l .
```

## Benchmarks

Run the offline harness benchmarks (3 passes with allocation stats):

```bash
go test -bench=. -benchmem -count=3 -run=^$ ./...
```

Measured on `2026-12-07` (`linux/amd64`, Go `1.27.0`, Intel Core i5-7200U @ 2.50GHz, 2 cores).
Numbers measure local harness overhead only and exclude Gemini API network latency:

| Benchmark | Workload | Median | 3-run range | Memory | Allocs |
|---|---|---:|---:|---:|---:|
| `BenchmarkMatchSlashCommands` | `/` prefix match + ghost suffix | 268 ns/op | 250-272 ns | 48 B/op | 1 |
| `BenchmarkRenderMarkdown` | Headings, bullets, inline code, fenced block | 8.9 us/op | 8.2-9.2 us | 4.5 KB/op | 40 |
| `BenchmarkResolvePath` | Nested relative path + symlink check | 33.3 us/op | 31.8-41.0 us | 3.3 KB/op | 39 |
| `BenchmarkReadFile10KB` | 10 KB file read via `os.OpenRoot` + binary check | 117.2 us/op | 112.6-122.5 us | 39.9 KB/op | 67 |
| `BenchmarkAgentTurnMockedTools` | Full turn (`list_dir` + `read_file` + reply, mocked LLM) | 255.7 us/op | 255.0-525.7 us | 25.9 KB/op | 245 |
| `BenchmarkFormatUnifiedDiff200Lines` | 200-line LCS numbered diff (3 edits) | 320.6 us/op | 312.6-334.3 us | 209 KB/op | 266 |
| `BenchmarkWriteFileAtomic10KB` | 10 KB atomic temp-file + `Rename` via `os.OpenRoot` | 450.1 us/op | 386.0-479.6 us | 4.4 KB/op | 64 |
| `BenchmarkSearchFiles50Files` | Recursive search across 50 files (~150 KB total) | 4.31 ms/op | 3.90-4.43 ms | 644 KB/op | 1,837 |
