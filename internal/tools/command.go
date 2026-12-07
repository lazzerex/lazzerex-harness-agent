package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

const (
	MaxCommandOutputBytes = 10 * 1024
	CommandTimeout        = 30 * time.Second
)

func CommandRiskWarning(command string) string {
	lower := strings.ToLower(command)
	riskyPatterns := []string{
		"sudo ",
		"rm -rf",
		"rm -fr",
		"chmod 777",
		"mkfs",
		"dd if=",
		"| sh",
		"| bash",
		"> /dev/",
		"..",
	}
	for _, pattern := range riskyPatterns {
		if strings.Contains(lower, pattern) {
			return "[warning] command matches risky pattern (" + strings.TrimSpace(pattern) + "); review carefully"
		}
	}
	return ""
}

func FormatCommandProposal(command string, theme ui.Theme) (string, error) {
	return FormatCommandProposalWithSandbox(command, "", theme)
}

func FormatCommandProposalWithSandbox(command, backend string, theme ui.Theme) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", errors.New("command is empty")
	}
	body := theme.Bold(ui.SanitizeTerminal(command))
	if warn := CommandRiskWarning(command); warn != "" {
		body += "\n" + theme.Bold(theme.Red(warn))
	}
	title := "Proposal: run_command"
	if strings.TrimSpace(backend) != "" {
		title = fmt.Sprintf("Proposal: run_command [sandbox: %s]", ui.SanitizeInline(backend))
	}
	return ui.RenderOpenFrame(title, body, theme.Yellow, theme), nil
}

func RunCommand(ctx context.Context, root, command string) (string, error) {
	return RunCommandWithSandbox(ctx, root, command, sandbox.Executor{Backend: sandbox.BackendOff})
}

func RunCommandWithSandbox(ctx context.Context, root, command string, execCfg sandbox.Executor) (string, error) {
	return runCommandWithTimeout(ctx, root, command, CommandTimeout, execCfg)
}

func runCommandWithTimeout(ctx context.Context, root, command string, timeout time.Duration, execCfg sandbox.Executor) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", errors.New("command is empty")
	}
	realRoot, err := sandbox.ResolveRoot(root)
	if err != nil {
		return "", err
	}

	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd, cleanup, err := execCfg.Command(cmdCtx, realRoot, command, scrubbedEnv(os.Environ()))
	if err != nil {
		return "", fmt.Errorf("prepare command: %w", err)
	}
	defer cleanup()

	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 200 * time.Millisecond

	output := &limitedBuffer{limit: MaxCommandOutputBytes}
	cmd.Stdout = output
	cmd.Stderr = output

	err = cmd.Run()
	if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("command timed out after %s", timeout)
	}

	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return "", fmt.Errorf("run command: %w", err)
		}
		exitCode = exitErr.ExitCode()
	}

	text := output.String()
	if text == "" {
		return fmt.Sprintf("exit_code: %d\n(no output)", exitCode), nil
	}
	return fmt.Sprintf("exit_code: %d\n%s", exitCode, text), nil
}

type limitedBuffer struct {
	limit     int
	buf       bytes.Buffer
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	remaining := l.limit - l.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			l.buf.Write(p[:remaining])
			l.truncated = true
		} else {
			l.buf.Write(p)
		}
	} else if len(p) > 0 {
		l.truncated = true
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	text := l.buf.String()
	if l.truncated {
		return text + "\n(truncated)"
	}
	return text
}

func isSensitiveEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	switch upper {
	case "GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"DATABASE_URL",
		"AWS_SESSION_TOKEN",
		"SSH_AUTH_SOCK",
		"GPG_AGENT_INFO",
		"DBUS_SESSION_BUS_ADDRESS":
		return true
	}
	sensitiveSuffixes := []string{
		"_KEY",
		"_APIKEY",
		"_TOKEN",
		"_SECRET",
		"_PASSWORD",
		"_CREDENTIAL",
		"_CREDENTIALS",
	}
	for _, suffix := range sensitiveSuffixes {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	return false
}

func scrubbedEnv(environ []string) []string {
	cleaned := make([]string, 0, len(environ))
	for _, entry := range environ {
		key, _, _ := strings.Cut(entry, "=")
		if isSensitiveEnvKey(key) {
			continue
		}
		cleaned = append(cleaned, entry)
	}
	return cleaned
}
