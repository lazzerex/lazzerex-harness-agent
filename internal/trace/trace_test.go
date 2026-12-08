package trace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
)

func TestValidateSessionIDRejectsTraversalAndBadChars(t *testing.T) {
	for _, valid := range []string{"20261209-020814-a1b2c3d4", "s1", "ABC-123"} {
		if err := ValidateSessionID(valid); err != nil {
			t.Fatalf("ValidateSessionID(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"",
		"-lead",
		"trail-",
		"../escape",
		"a/b",
		"a\\b",
		"sess.jsonl",
		"has space",
		"bad\x1b[31m",
		strings.Repeat("a", MaxSessionIDLen+1),
	} {
		if err := ValidateSessionID(invalid); err == nil {
			t.Fatalf("ValidateSessionID(%q) expected error, got nil", invalid)
		}
	}
}

func TestRecorderRoundTripPermissionsAndRedaction(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	secret := "AIzaSuperSecretKey999"

	rec, err := NewRecorder(dir, "20261209-100000-abcd1234", "model-a", "/tmp/work", secret)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	defer rec.Close()

	uMsg := llm.NewTextMessage(llm.RoleUser, "check key "+secret)
	if err := rec.Record(Event{Type: EventMessage, Message: &uMsg}); err != nil {
		t.Fatalf("record user message: %v", err)
	}
	if err := rec.Record(Event{
		Type:       EventLLMCall,
		Model:      "model-a",
		DurationMS: 42,
		Usage:      &llm.Usage{PromptTokens: 100, OutputTokens: 20, TotalTokens: 120},
	}); err != nil {
		t.Fatalf("record llm call: %v", err)
	}
	if err := rec.Record(Event{
		Type:       EventToolCall,
		Tool:       "read_file",
		Decision:   "auto",
		DurationMS: 5,
		Error:      "failed with " + secret,
	}); err != nil {
		t.Fatalf("record tool call: %v", err)
	}
	mMsg := llm.Message{
		Role: llm.RoleModel,
		Parts: []llm.Part{
			{Text: "done without " + secret, ThoughtSignature: []byte{0xde, 0xad}},
		},
	}
	if err := rec.Record(Event{Type: EventMessage, Message: &mMsg}); err != nil {
		t.Fatalf("record model message: %v", err)
	}

	tracePath := filepath.Join(dir, "20261209-100000-abcd1234.jsonl")
	info, err := os.Stat(tracePath)
	if err != nil {
		t.Fatalf("stat trace file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("trace file mode = %04o, want 0600", perm)
	}
	raw, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatalf("read trace file: %v", err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("secret leaked into trace file:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in trace file:\n%s", string(raw))
	}

	history, meta, err := LoadSession(dir, "20261209-100000-abcd1234")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history len = %d, want 2", len(history))
	}
	if history[0].Parts[0].Text != "check key [REDACTED]" {
		t.Fatalf("user msg = %q", history[0].Parts[0].Text)
	}
	if len(history[1].Parts[0].ThoughtSignature) != 2 || history[1].Parts[0].ThoughtSignature[0] != 0xde {
		t.Fatalf("ThoughtSignature lost in JSONL round-trip")
	}
	if meta.Model != "model-a" || meta.Turns != 1 || meta.ToolCalls != 1 || meta.LastPromptTokens != 100 {
		t.Fatalf("unexpected meta: %+v", meta)
	}
}

func TestCompactResetListAndSymlinkRejection(t *testing.T) {
	dir := t.TempDir()
	rec, err := NewRecorder(dir, "sess-1", "model-a", ".", "")
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	m1 := llm.NewTextMessage(llm.RoleUser, "first prompt")
	m2 := llm.NewTextMessage(llm.RoleModel, "first answer")
	_ = rec.Record(Event{Type: EventMessage, Message: &m1})
	_ = rec.Record(Event{Type: EventMessage, Message: &m2})
	_ = rec.Record(Event{
		Type: EventCompact,
		History: []llm.Message{
			llm.NewTextMessage(llm.RoleUser, "Previous conversation summary:"),
			llm.NewTextMessage(llm.RoleModel, "- summarized"),
		},
	})
	_ = rec.Close()

	history, _, err := LoadSession(dir, "sess-1")
	if err != nil {
		t.Fatalf("LoadSession after compact: %v", err)
	}
	if len(history) != 2 || history[1].Parts[0].Text != "- summarized" {
		t.Fatalf("unexpected compacted history: %+v", history)
	}

	rec2, err := NewRecorder(dir, "sess-2", "model-b", ".", "")
	if err != nil {
		t.Fatalf("NewRecorder sess-2: %v", err)
	}
	m3 := llm.NewTextMessage(llm.RoleUser, "newer prompt")
	_ = rec2.Record(Event{Type: EventMessage, Message: &m3})
	_ = rec2.Close()

	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filepath.Join(dir, "sess-2.jsonl"), future, future)

	outside := filepath.Join(t.TempDir(), "secret.jsonl")
	_ = os.WriteFile(outside, []byte("{}\n"), 0o600)
	_ = os.Symlink(outside, filepath.Join(dir, "sess-link.jsonl"))

	if _, _, err := LoadSession(dir, "sess-link"); err == nil {
		t.Fatal("expected symlink session to be rejected")
	}
	if _, _, err := LoadSession(dir, "../escape"); err == nil {
		t.Fatal("expected path traversal session ID to be rejected")
	}

	list, err := ListSessions(dir, 10)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(list) != 2 || list[0].ID != "sess-2" || list[1].ID != "sess-1" {
		t.Fatalf("unexpected session list: %+v", list)
	}
	if list[0].Preview != "newer prompt" {
		t.Fatalf("preview = %q, want newer prompt", list[0].Preview)
	}
}

func TestSecuritySymlinkDirPermsOverlapValidationAndNestedRedaction(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real-traces")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	linkDir := filepath.Join(base, "link-traces")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	if _, err := NewRecorder(linkDir, "s1", "m", ".", ""); err == nil {
		t.Fatal("expected symlink traceDir to be rejected by NewRecorder")
	}
	if _, _, err := LoadSession(linkDir, "s1"); err == nil {
		t.Fatal("expected symlink traceDir to be rejected by LoadSession")
	}
	if _, err := ListSessions(linkDir, 10); err == nil {
		t.Fatal("expected symlink traceDir to be rejected by ListSessions")
	}

	preExisting := filepath.Join(realDir, "loose.jsonl")
	if err := os.WriteFile(preExisting, nil, 0o644); err != nil {
		t.Fatalf("write loose file: %v", err)
	}
	specialSecret := `sec<ret>&"123`
	rec, err := NewRecorder(realDir, "loose", "m", ".", specialSecret)
	if err != nil {
		t.Fatalf("NewRecorder on 0755 dir: %v", err)
	}
	nestedMsg := llm.Message{
		Role: llm.RoleModel,
		Parts: []llm.Part{{
			ToolCall: &llm.ToolCall{
				ID:   "c1",
				Name: "run_command",
				Args: map[string]any{
					"nested": map[string]any{"list": []any{"val=" + specialSecret}},
				},
			},
		}},
	}
	if err := rec.Record(Event{Type: EventMessage, Message: &nestedMsg}); err != nil {
		t.Fatalf("Record nested: %v", err)
	}
	_ = rec.Close()

	dirInfo, err := os.Stat(realDir)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("trace dir mode = %04o, want 0700", dirInfo.Mode().Perm())
	}
	fileInfo, err := os.Stat(preExisting)
	if err != nil || fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("trace file mode = %04o, want 0600", fileInfo.Mode().Perm())
	}
	raw, _ := os.ReadFile(preExisting)
	if strings.Contains(string(raw), "sec") || strings.Contains(string(raw), `\u003c`) {
		t.Fatalf("nested special secret leaked in trace file:\n%s", string(raw))
	}

	workdir := filepath.Join(base, "workspace")
	if err := os.Mkdir(workdir, 0o755); err != nil {
		t.Fatalf("mkdir workdir: %v", err)
	}
	if err := ValidateTraceDirOutsideWorkdir(workdir, workdir); err == nil {
		t.Fatal("expected traceDir == workdir to fail")
	}
	if err := ValidateTraceDirOutsideWorkdir(filepath.Join(workdir, "sub", "traces"), workdir); err == nil {
		t.Fatal("expected nested non-existent traceDir inside workdir to fail")
	}
	if err := ValidateTraceDirOutsideWorkdir(realDir, workdir); err != nil {
		t.Fatalf("expected sibling traceDir to pass, got %v", err)
	}

	badRolePath := filepath.Join(realDir, "bad-role.jsonl")
	_ = os.WriteFile(badRolePath, []byte(`{"type":"message","message":{"role":"system","parts":[{"text":"hi"}]}}`+"\n"), 0o600)
	if _, _, err := LoadSession(realDir, "bad-role"); err == nil {
		t.Fatal("expected invalid role in trace file to fail LoadSession")
	}

	mixedPartPath := filepath.Join(realDir, "mixed-part.jsonl")
	_ = os.WriteFile(mixedPartPath, []byte(`{"type":"message","message":{"role":"model","parts":[{"tool_call":{"name":"a"},"tool_result":{"name":"a","output":"x"}}]}}`+"\n"), 0o600)
	if _, _, err := LoadSession(realDir, "mixed-part"); err == nil {
		t.Fatal("expected mixed tool_call + tool_result part to fail LoadSession")
	}
}

func BenchmarkTraceRecord(b *testing.B) {
	rec, err := NewRecorder(b.TempDir(), "bench-sess", "model-a", "/work", "bench-secret-key")
	if err != nil {
		b.Fatal(err)
	}
	defer rec.Close()
	msg := llm.NewTextMessage(llm.RoleUser, "inspect main.go and summarize findings")

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := rec.Record(Event{Type: EventMessage, Message: &msg}); err != nil {
			b.Fatal(err)
		}
	}
}
