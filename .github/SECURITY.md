# Security Policy

## Supported Versions

Security fixes are provided for the latest commit on the `main` branch.

## Reporting a Vulnerability

If you discover a potential security vulnerability in `lazzerex-harness-agent`, please report it privately rather than opening a public issue.

Use GitHub's private vulnerability reporting feature under the **Security** tab of this repository if enabled. If private reporting is unavailable, contact the repository maintainer privately before disclosing technical details.

## What to Include

- Description of the vulnerability and affected package/file.
- Steps to reproduce or a minimal proof of concept.
- Potential impact and any suggested fix.

Do not include real API keys, tokens, or personal data in reports.

## Scope

In-scope reports include:

- Workspace path confinement bypasses in `internal/sandbox` or `internal/tools` (traversal, symlink escapes, `.git` or `.env*` access, FIFO/device hangs).
- Approval bypasses or proposal spoofing (for example, terminal escape injection or TOCTOU snapshot bypasses).
- Secret or credential leakage in logs, errors, `.env` parsing, or child command environments.
- Known vulnerabilities in Go module dependencies.

## Known Limitations

- **`run_command` is not an OS sandbox.** Approved shell commands run via `sh -c` with the user's account permissions. Reviewing the exact command text before answering `y` is the current execution boundary.
- **Free-tier API privacy.** When using the Gemini API free tier, Google may review prompts and responses and use them to improve its products. Do not send secrets or confidential code on the free tier.

## Security Practices

- No secrets or credentials are committed to the repository; `.env` is gitignored.
- File tools enforce confinement through `internal/sandbox` and Go `os.OpenRoot` with atomic temp-file writes.
- CI runs `govulncheck ./...` on every push and pull request.
