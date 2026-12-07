package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

func TestListDirMarksDirsHidesForbiddenAndTruncates(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("K=V"), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	out, err := ListDir(root, "")
	if err != nil {
		t.Fatalf("ListDir: %v", err)
	}
	if !strings.Contains(out, "sub/") || !strings.Contains(out, "a.txt") {
		t.Fatalf("unexpected listing: %q", out)
	}
	if strings.Contains(out, ".env") {
		t.Fatalf("listing must hide .env: %q", out)
	}

	bigDir := t.TempDir()
	for i := 0; i < MaxListDirEntries+5; i++ {
		name := filepath.Join(bigDir, fmt.Sprintf("f%03d.txt", i))
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	bigOut, err := ListDir(bigDir, ".")
	if err != nil {
		t.Fatalf("ListDir big: %v", err)
	}
	if !strings.Contains(bigOut, "(truncated)") {
		t.Fatalf("expected truncation note, got %q", bigOut)
	}
}

func TestReadFileNormalTruncatedAndBinary(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	got, err := ReadFile(root, "hello.txt")
	if err != nil || got != "hello world" {
		t.Fatalf("ReadFile = (%q, %v), want (%q, nil)", got, err, "hello world")
	}

	large := strings.Repeat("a", MaxReadFileBytes+100)
	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte(large), 0o644); err != nil {
		t.Fatalf("write big: %v", err)
	}
	gotBig, err := ReadFile(root, "big.txt")
	if err != nil {
		t.Fatalf("ReadFile big: %v", err)
	}
	if !strings.HasSuffix(gotBig, "\n(truncated)") {
		t.Fatalf("expected truncated suffix")
	}

	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0x41, 0x00, 0x42}, 0o644); err != nil {
		t.Fatalf("write bin: %v", err)
	}
	if _, err := ReadFile(root, "bin.dat"); err == nil {
		t.Fatal("expected error for binary file, got nil")
	}
}

func TestWriteFileAtomicAndDiffProposal(t *testing.T) {
	root := t.TempDir()
	plain := ui.Theme{Color: false}

	var manyLines strings.Builder
	for i := 1; i <= 45; i++ {
		fmt.Fprintf(&manyLines, "line %d\n", i)
	}
	proposal, snapNew, err := FormatWriteProposal(root, "nested/doc.txt", manyLines.String(), plain)
	if err != nil {
		t.Fatalf("FormatWriteProposal new: %v", err)
	}
	if snapNew.Exists {
		t.Fatalf("expected Exists=false for new file snapshot")
	}
	if !strings.Contains(proposal, "45 lines") || !strings.Contains(proposal, "5 more lines") {
		t.Fatalf("unexpected new file proposal: %q", proposal)
	}
	if strings.Contains(proposal, "line 41") {
		t.Fatalf("proposal must show at most 40 lines: %q", proposal)
	}

	if _, err := WriteFileChecked(root, "nested/doc.txt", "alpha\nbeta\n", snapNew); err != nil {
		t.Fatalf("WriteFileChecked: %v", err)
	}
	if err := os.Chmod(filepath.Join(root, "nested/doc.txt"), 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}

	overwriteProp, snapExisting, err := FormatWriteProposal(root, "nested/doc.txt", "alpha\ngamma\n", plain)
	if err != nil {
		t.Fatalf("FormatWriteProposal overwrite: %v", err)
	}
	if !strings.Contains(overwriteProp, "will OVERWRITE existing file") || !strings.Contains(overwriteProp, "- beta") || !strings.Contains(overwriteProp, "+ gamma") {
		t.Fatalf("unexpected overwrite diff proposal: %q", overwriteProp)
	}

	if _, err := WriteFileChecked(root, "nested/doc.txt", "alpha\ngamma\n", snapExisting); err != nil {
		t.Fatalf("overwrite WriteFileChecked: %v", err)
	}
	if _, err := WriteFileChecked(root, "nested/doc.txt", "stale", snapExisting); err == nil {
		t.Fatal("expected TOCTOU rejection when writing with stale snapshot")
	}
	if got, err := os.ReadFile(filepath.Join(root, "nested/doc.txt")); err != nil || string(got) != "alpha\ngamma\n" {
		t.Fatalf("stale write must leave file intact: %q", string(got))
	}
	info, err := os.Stat(filepath.Join(root, "nested/doc.txt"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("expected preserved mode 0755, got %v err=%v", info.Mode().Perm(), err)
	}

	entries, err := os.ReadDir(filepath.Join(root, "nested"))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".lazzerex-tmp-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}

	if _, err := WriteFile(root, "../escape.txt", "nope"); err == nil {
		t.Fatal("expected escape write to fail")
	}
}

func TestEditFileAndDiffProposal(t *testing.T) {
	root := t.TempDir()
	plain := ui.Theme{Color: false}
	target := filepath.Join(root, "app.py")
	initial := "x = 1\ny = 2\nz = 1\n"
	if err := os.WriteFile(target, []byte(initial), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}

	if _, err := EditFile(root, "app.py", "missing", "new"); err == nil {
		t.Fatal("expected error for missing old_text")
	}
	if _, err := EditFile(root, "app.py", "1", "9"); err == nil {
		t.Fatal("expected error for ambiguous old_text")
	}
	if _, err := EditFile(root, "app.py", "", "x"); err == nil {
		t.Fatal("expected error for empty old_text")
	}
	if _, err := EditFile(root, "app.py", "y = 2", "y = 2"); err == nil {
		t.Fatal("expected error for identical old_text and new_text")
	}

	afterFail, err := os.ReadFile(target)
	if err != nil || string(afterFail) != initial {
		t.Fatalf("failed edit must leave file intact: %q", string(afterFail))
	}

	proposal, snap, err := FormatEditProposal(root, "app.py", "y = 2", "y = 42", plain)
	if err != nil {
		t.Fatalf("FormatEditProposal: %v", err)
	}
	if !strings.Contains(proposal, "- y = 2") || !strings.Contains(proposal, "+ y = 42") {
		t.Fatalf("unexpected edit diff proposal: %q", proposal)
	}

	if _, err := EditFileChecked(root, "app.py", "y = 2", "y = 42", snap); err != nil {
		t.Fatalf("EditFileChecked: %v", err)
	}
	updated, err := os.ReadFile(target)
	if err != nil || string(updated) != "x = 1\ny = 42\nz = 1\n" {
		t.Fatalf("updated = (%q, %v)", string(updated), err)
	}

	if _, err := EditFileChecked(root, "app.py", "y = 42", "y = 99", snap); err == nil {
		t.Fatal("expected TOCTOU rejection on stale edit snapshot")
	}
}

func TestReadAndSearchRejectOrSkipFIFO(t *testing.T) {
	root := t.TempDir()
	fifoPath := filepath.Join(root, "pipe.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "normal.txt"), []byte("findme\n"), 0o644); err != nil {
		t.Fatalf("write normal: %v", err)
	}

	if _, err := ReadFile(root, "pipe.fifo"); err == nil {
		t.Fatal("expected ReadFile to reject FIFO")
	}
	res, err := SearchFiles(root, "findme", ".")
	if err != nil || !strings.Contains(res, "normal.txt:1: findme") {
		t.Fatalf("SearchFiles with FIFO = (%q, %v)", res, err)
	}
}

func TestSearchFilesAndTreeSummary(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "hello.py"), []byte("def Greet():\n    return 'hi'\n"), 0o644); err != nil {
		t.Fatalf("write hello.py: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("GREET=secret\n"), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte("greet\x00binary"), 0o644); err != nil {
		t.Fatalf("write bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "ext.txt"), []byte("greet outside"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "ext.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	found, err := SearchFiles(root, "greet", "")
	if err != nil {
		t.Fatalf("SearchFiles: %v", err)
	}
	if !strings.Contains(found, "src/hello.py:1: def Greet():") {
		t.Fatalf("expected match in src/hello.py, got %q", found)
	}
	if strings.Contains(found, ".env") || strings.Contains(found, "bin.dat") || strings.Contains(found, "link.txt") {
		t.Fatalf("search leaked forbidden/binary/symlink file: %q", found)
	}

	tree, err := TreeSummary(root)
	if err != nil {
		t.Fatalf("TreeSummary: %v", err)
	}
	if !strings.Contains(tree, "src/") || !strings.Contains(tree, "  hello.py") || strings.Contains(tree, ".env") || strings.Contains(tree, "link.txt") {
		t.Fatalf("unexpected tree:\n%s", tree)
	}
}

func TestRunCommandExitCodeTimeoutTruncationEnvScrubAndRiskWarning(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GEMINI_API_KEY", "SECRET_KEY_VALUE")
	t.Setenv("GITHUB_TOKEN", "GH_SECRET_TOKEN")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "AWS_SECRET_VAL")
	t.Setenv("DB_PASSWORD", "DB_PASS_VAL")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/ssh-secret.sock")
	t.Setenv("GPG_AGENT_INFO", "/tmp/gpg-secret")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus")
	plain := ui.Theme{Color: false}

	ansiProp, err := FormatCommandProposal("rm -rf /\r\x1b[2Kls -la", plain)
	if err != nil {
		t.Fatalf("FormatCommandProposal ansi: %v", err)
	}
	if strings.ContainsRune(ansiProp, '\x1b') || strings.ContainsRune(ansiProp, '\r') {
		t.Fatalf("command proposal leaked raw ANSI/CR: %q", ansiProp)
	}

	riskProp, err := FormatCommandProposal("sudo rm -rf /tmp/x", plain)
	if err != nil || !strings.Contains(riskProp, "[warning]") {
		t.Fatalf("expected risky command warning, got (%q, %v)", riskProp, err)
	}
	safeProp, err := FormatCommandProposal("ls -la", plain)
	if err != nil || strings.Contains(safeProp, "[warning]") {
		t.Fatalf("unexpected warning for ls: (%q, %v)", safeProp, err)
	}

	out, err := RunCommand(context.Background(), root, "printf 'ok'; printf 'err' >&2")
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	if !strings.HasPrefix(out, "exit_code: 0\n") || !strings.Contains(out, "ok") || !strings.Contains(out, "err") {
		t.Fatalf("unexpected output: %q", out)
	}

	failOut, err := RunCommand(context.Background(), root, "echo boom; exit 7")
	if err != nil {
		t.Fatalf("non-zero exit should return output without Go error: %v", err)
	}
	if !strings.HasPrefix(failOut, "exit_code: 7\n") || !strings.Contains(failOut, "boom") {
		t.Fatalf("unexpected non-zero output: %q", failOut)
	}

	envOut, err := RunCommand(context.Background(), root, "printf '%s|%s|%s|%s|%s|%s|%s|%s' \"$GEMINI_API_KEY\" \"$GITHUB_TOKEN\" \"$AWS_SECRET_ACCESS_KEY\" \"$DB_PASSWORD\" \"$SSH_AUTH_SOCK\" \"$GPG_AGENT_INFO\" \"$DBUS_SESSION_BUS_ADDRESS\" \"$PATH\"")
	if err != nil {
		t.Fatalf("RunCommand env check: %v", err)
	}
	for _, secret := range []string{"SECRET_KEY_VALUE", "GH_SECRET_TOKEN", "AWS_SECRET_VAL", "DB_PASS_VAL", "ssh-secret.sock", "gpg-secret", "/run/user/1000/bus"} {
		if strings.Contains(envOut, secret) {
			t.Fatalf("secret %q leaked into run_command: %q", secret, envOut)
		}
	}
	if !strings.Contains(envOut, "/") {
		t.Fatalf("expected PATH to remain available, got %q", envOut)
	}

	bigOut, err := RunCommand(context.Background(), root, "dd if=/dev/zero bs=1024 count=20 2>/dev/null | tr '\\0' 'x'")
	if err != nil {
		t.Fatalf("RunCommand big: %v", err)
	}
	if !strings.HasSuffix(bigOut, "\n(truncated)") {
		t.Fatalf("expected truncated output for >10KB command output")
	}

	if _, err := runCommandWithTimeout(context.Background(), root, "sleep 5", 100*time.Millisecond, sandbox.Executor{Backend: sandbox.BackendOff}); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}

	bwrapProp, err := FormatCommandProposalWithSandbox("ls -la", sandbox.BackendBwrap, plain)
	if err != nil || !strings.Contains(bwrapProp, "[sandbox: bwrap]") {
		t.Fatalf("expected [sandbox: bwrap] in proposal, got (%q, %v)", bwrapProp, err)
	}

	if execCfg, err := sandbox.DetectExecutor(sandbox.ExecModeBwrap); err == nil {
		outside := t.TempDir()
		secret := filepath.Join(outside, "outside.env")
		if err := os.WriteFile(secret, []byte("SECRET_OUTSIDE\n"), 0o600); err != nil {
			t.Fatalf("write secret: %v", err)
		}
		sbxOut, err := RunCommandWithSandbox(context.Background(), root, fmt.Sprintf("cat %q", secret), execCfg)
		if err != nil {
			t.Fatalf("RunCommandWithSandbox: %v", err)
		}
		if strings.HasPrefix(sbxOut, "exit_code: 0\n") || strings.Contains(sbxOut, "SECRET_OUTSIDE") {
			t.Fatalf("sandboxed command leaked outside secret: %q", sbxOut)
		}
	}
}

func TestReadFileRangeSlicesAndBounds(t *testing.T) {
	root := t.TempDir()
	var content strings.Builder
	for i := 1; i <= 420; i++ {
		fmt.Fprintf(&content, "row-%d\n", i)
	}
	if err := os.WriteFile(filepath.Join(root, "long.txt"), []byte(content.String()), 0o644); err != nil {
		t.Fatalf("write long.txt: %v", err)
	}

	slice, err := ReadFileRange(root, "long.txt", 10, 12)
	if err != nil {
		t.Fatalf("ReadFileRange 10-12: %v", err)
	}
	want := "10: row-10\n11: row-11\n12: row-12"
	if slice != want {
		t.Fatalf("slice = %q, want %q", slice, want)
	}

	capped, err := ReadFileRange(root, "long.txt", 0, 0)
	if err != nil {
		t.Fatalf("ReadFileRange capped: %v", err)
	}
	if !strings.Contains(capped, "(truncated; showing lines 1-400 of 420)") {
		t.Fatalf("expected 400-line cap note, got tail: %q", capped[len(capped)-80:])
	}

	if _, err := ReadFileRange(root, "long.txt", 20, 10); err == nil {
		t.Fatal("expected error when end_line < start_line")
	}
	if _, err := ReadFileRange(root, "long.txt", 500, 510); err == nil {
		t.Fatal("expected error when start_line exceeds file length")
	}
	if _, err := ReadFileRange(root, "long.txt", -1, 5); err == nil {
		t.Fatal("expected error for negative start_line")
	}
}

func TestGlobFilesMatchesAndSkipsForbiddenAndSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src", "sub"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "sub", "app.py"), []byte("pass\n"), 0o644); err != nil {
		t.Fatalf("write app.py: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("K=V\n"), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "ext.py"), []byte("pass\n"), 0o644); err != nil {
		t.Fatalf("write ext.py: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "ext.py"), filepath.Join(root, "link.py")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	gotPy, err := GlobFiles(root, "src/**/*.py", ".")
	if err != nil || gotPy != "src/sub/app.py" {
		t.Fatalf("GlobFiles src/**/*.py = (%q, %v)", gotPy, err)
	}

	gotAllPy, err := GlobFiles(root, "*.py", ".")
	if err != nil || gotAllPy != "src/sub/app.py" {
		t.Fatalf("GlobFiles *.py = (%q, %v)", gotAllPy, err)
	}
	if strings.Contains(gotAllPy, "link.py") {
		t.Fatalf("GlobFiles must skip symlinks: %q", gotAllPy)
	}

	gotEnv, err := GlobFiles(root, ".env*", ".")
	if err != nil || gotEnv != "(no matching files)" {
		t.Fatalf("GlobFiles .env* = (%q, %v)", gotEnv, err)
	}
}

func TestOutputStoreShuntAndReadSlice(t *testing.T) {
	store := NewOutputStore()
	if got := store.Shunt("short", 100); got != "short" {
		t.Fatalf("short text should not be shunted: %q", got)
	}

	var big strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&big, "line-%02d-payload\n", i)
	}
	shunted := store.Shunt(big.String(), 120)
	if !strings.Contains(shunted, "out-1") || !strings.Contains(shunted, "line-01") || !strings.Contains(shunted, "line-50") {
		t.Fatalf("expected head, tail, and out-1 id in shunted output: %q", shunted)
	}

	slice, err := store.ReadSlice("out-1", 25, 26)
	if err != nil {
		t.Fatalf("ReadSlice: %v", err)
	}
	if slice != "25: line-25-payload\n26: line-26-payload" {
		t.Fatalf("ReadSlice = %q", slice)
	}
	if _, err := store.ReadSlice("out-999", 1, 5); err == nil {
		t.Fatal("expected error for missing output id")
	}
}

func BenchmarkReadFile10KB(b *testing.B) {
	root := b.TempDir()
	payload := strings.Repeat("func example() { return }\n", 400)
	if err := os.WriteFile(filepath.Join(root, "sample.go"), []byte(payload), 0o644); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := ReadFile(root, "sample.go"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWriteFileAtomic10KB(b *testing.B) {
	root := b.TempDir()
	payload := strings.Repeat("func example() { return }\n", 400)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := WriteFile(root, "out.go", payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchFiles50Files(b *testing.B) {
	root := b.TempDir()
	var body strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&body, "line %d: ordinary code content for workspace search benchmark\n", i)
	}
	baseContent := body.String()
	matchContent := baseContent + "func TargetNeedle() error { return nil }\n"

	for i := 0; i < 50; i++ {
		dir := filepath.Join(root, fmt.Sprintf("pkg%02d", i%5))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			b.Fatal(err)
		}
		content := baseContent
		if i%10 == 0 {
			content = matchContent
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file%02d.go", i)), []byte(content), 0o644); err != nil {
			b.Fatal(err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := SearchFiles(root, "TargetNeedle", "."); err != nil {
			b.Fatal(err)
		}
	}
}
