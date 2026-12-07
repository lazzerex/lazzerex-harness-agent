package sandbox

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if MaybeRunLandlockHelper(os.Args) {
		return
	}
	os.Exit(m.Run())
}

func TestDetectExecutorModes(t *testing.T) {
	offExec, err := DetectExecutor(ExecModeOff)
	if err != nil {
		t.Fatalf("DetectExecutor(off): %v", err)
	}
	if offExec.ActiveBackend() != BackendOff || offExec.Warning == "" {
		t.Fatalf("unexpected off executor: %+v", offExec)
	}

	if _, err := DetectExecutor("invalid"); err == nil {
		t.Fatal("expected error for invalid sandbox mode")
	}

	autoExec, err := DetectExecutor(ExecModeAuto)
	if err != nil {
		t.Fatalf("DetectExecutor(auto): %v", err)
	}
	switch autoExec.ActiveBackend() {
	case BackendBwrap, BackendLandlock, BackendOff:
	default:
		t.Fatalf("unexpected backend: %q", autoExec.ActiveBackend())
	}
}

func runSandboxed(t *testing.T, execCfg Executor, root, command string) (string, error) {
	t.Helper()
	realRoot, err := ResolveRoot(root)
	if err != nil {
		t.Fatalf("ResolveRoot: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd, cleanup, err := execCfg.Command(ctx, realRoot, command, os.Environ())
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	defer cleanup()

	out, runErr := cmd.CombinedOutput()
	return string(out), runErr
}

func verifySandboxIsolation(t *testing.T, execCfg Executor, checkNet bool) {
	t.Helper()
	workdir := t.TempDir()
	outside := t.TempDir()

	secretPath := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("TOP_SECRET_VALUE\n"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	escapedWrite := filepath.Join(outside, "escaped.txt")

	out, err := runSandboxed(t, execCfg, workdir, "echo inside-ok > inner.txt && cat inner.txt && printf '' >/dev/null")
	if err != nil {
		t.Fatalf("%s: expected workdir read/write to succeed, err=%v out=%q", execCfg.ActiveBackend(), err, out)
	}
	if strings.TrimSpace(out) != "inside-ok" {
		t.Fatalf("%s: workdir output = %q, want inside-ok", execCfg.ActiveBackend(), out)
	}

	readOut, readErr := runSandboxed(t, execCfg, workdir, fmt.Sprintf("cat %q", secretPath))
	if readErr == nil || strings.Contains(readOut, "TOP_SECRET_VALUE") {
		t.Fatalf("%s: sandbox allowed reading outside file: err=%v out=%q", execCfg.ActiveBackend(), readErr, readOut)
	}

	writeOut, writeErr := runSandboxed(t, execCfg, workdir, fmt.Sprintf("echo pwn > %q", escapedWrite))
	if writeErr == nil {
		t.Fatalf("%s: sandbox allowed writing outside workdir: out=%q", execCfg.ActiveBackend(), writeOut)
	}
	if _, statErr := os.Stat(escapedWrite); !os.IsNotExist(statErr) {
		t.Fatalf("%s: outside file was created despite sandbox", execCfg.ActiveBackend())
	}

	if checkNet {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen tcp: %v", err)
		}
		defer ln.Close()
		addr := ln.Addr().(*net.TCPAddr)

		var netCmd string
		if _, err := exec.LookPath("python3"); err == nil {
			netCmd = fmt.Sprintf("python3 -c \"import socket; s=socket.create_connection(('127.0.0.1', %d), timeout=1); s.close()\"", addr.Port)
		} else {
			netCmd = fmt.Sprintf("bash -c 'exec 3<>/dev/tcp/127.0.0.1/%d'", addr.Port)
		}
		netOut, netErr := runSandboxed(t, execCfg, workdir, netCmd)
		if netErr == nil {
			t.Fatalf("%s: sandbox allowed outbound TCP connect to 127.0.0.1:%d: out=%q", execCfg.ActiveBackend(), addr.Port, netOut)
		}
	}
}

func TestBwrapSandboxIsolation(t *testing.T) {
	execCfg, err := DetectExecutor(ExecModeBwrap)
	if err != nil {
		t.Skipf("bwrap unavailable: %v", err)
	}
	verifySandboxIsolation(t, execCfg, true)

	workdir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workdir, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workdir, ".env"), []byte("TOP_ENV_SECRET=123\n"), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workdir, "sub", ".env.local"), []byte("SUB_ENV_SECRET=456\n"), 0o600); err != nil {
		t.Fatalf("write sub/.env.local: %v", err)
	}
	out, _ := runSandboxed(t, execCfg, workdir, "cat .env sub/.env.local")
	if strings.Contains(out, "TOP_ENV_SECRET") || strings.Contains(out, "SUB_ENV_SECRET") {
		t.Fatalf("bwrap leaked workdir .env secret: %q", out)
	}
	if writeOut, writeErr := runSandboxed(t, execCfg, workdir, "echo x > .env"); writeErr == nil {
		t.Fatalf("bwrap allowed overwriting masked .env: %q", writeOut)
	}
}

func TestLandlockSandboxIsolation(t *testing.T) {
	execCfg, err := DetectExecutor(ExecModeLandlock)
	if err != nil {
		t.Skipf("landlock unavailable: %v", err)
	}
	verifySandboxIsolation(t, execCfg, execCfg.LandlockABI >= 4)

	if execCfg.LandlockABI >= 6 {
		workdir := t.TempDir()
		sigOut, sigErr := runSandboxed(t, execCfg, workdir, fmt.Sprintf("kill -0 %d", os.Getpid()))
		if sigErr == nil {
			t.Fatalf("landlock ABI %d allowed signaling parent pid %d: %q", execCfg.LandlockABI, os.Getpid(), sigOut)
		}
	}
}
