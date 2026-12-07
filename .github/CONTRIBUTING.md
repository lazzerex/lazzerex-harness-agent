# Contributing to lazzerex-harness-agent

Thank you for your interest in contributing to `lazzerex-harness-agent`.

This project is a small coding-agent harness in Go built around explicit human approval, workspace confinement, and minimal dependencies. Bug fixes, security improvements, tests, and focused feature work are welcome.

## Before You Start

1. Read the [README](../README.md) to understand the architecture, tools, and security boundaries.
2. Search existing issues and pull requests to avoid duplicate work.
3. For larger changes or new dependencies, open an issue first to discuss the design.
4. Keep pull requests focused on a single concern.

## Prerequisites

- Go 1.27+ (matching `go.mod`)
- Linux
- Make (optional; commands can also be run directly with `go`)

## Local Setup

```bash
git clone https://github.com/lazzerex/lazzerex-harness-agent.git
cd lazzerex-harness-agent
go mod download
```

Unit tests run completely offline and do not require a `GEMINI_API_KEY`. To test live runs:

```bash
cp .env.example .env
chmod 600 .env
```

Never commit `.env`, API keys, or `workspace/` files.

## Development Workflow

1. Fork the repository and create a dedicated branch.
2. Make your changes while preserving workspace confinement and approval boundaries.
3. Add or update unit tests covering the new behavior or bug fix.
4. Run all checks locally before opening a pull request:

```bash
make check
```

This runs `gofmt`, `go vet ./...`, `go build ./...`, and `go test -race -count=1 ./...`.

## Commit Messages

Use [Conventional Commits](https://www.conventionalcommits.org/):

- `feat:` new functionality
- `fix:` bug fixes
- `test:` test additions or updates
- `docs:` documentation changes
- `refactor:` code restructuring without behavior change
- `chore:` tooling, dependencies, or maintenance
- `ci:` workflow updates

Keep subjects imperative, concise (under 72 characters), and without a trailing period.

## Security Boundaries

Do not weaken any of the following without explicit discussion:

- File tools must remain confined to `AGENT_WORKDIR` via `internal/sandbox` and `os.OpenRoot`, rejecting `.git` and `.env` / `.env.*`.
- Mutating tools (`write_file`, `edit_file`, `run_command`) must require explicit `y/n` approval.
- Untrusted strings displayed in proposals, diffs, and replies must pass through terminal control-character sanitization.

## License

By contributing to `lazzerex-harness-agent`, you agree that your contributions will be licensed under the MIT License.
