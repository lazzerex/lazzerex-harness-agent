package trace

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
)

const (
	MaxSessionIDLen   = 64
	maxSessionBytes   = 16 * 1024 * 1024
	maxTraceLineBytes = 2 * 1024 * 1024
	defaultListLimit  = 20
)

type EventType string

const (
	EventSessionStart EventType = "session_start"
	EventMessage      EventType = "message"
	EventLLMCall      EventType = "llm_call"
	EventToolCall     EventType = "tool_call"
	EventHistoryReset EventType = "history_reset"
	EventCompact      EventType = "compact"
)

type Event struct {
	Timestamp  time.Time     `json:"ts"`
	Type       EventType     `json:"type"`
	SessionID  string        `json:"session_id,omitempty"`
	Model      string        `json:"model,omitempty"`
	Workdir    string        `json:"workdir,omitempty"`
	Message    *llm.Message  `json:"message,omitempty"`
	Tool       string        `json:"tool,omitempty"`
	Decision   string        `json:"decision,omitempty"`
	DurationMS int64         `json:"duration_ms,omitempty"`
	Usage      *llm.Usage    `json:"usage,omitempty"`
	Error      string        `json:"error,omitempty"`
	History    []llm.Message `json:"history,omitempty"`
}

type SessionMeta struct {
	ID               string
	Model            string
	Workdir          string
	StartedAt        time.Time
	UpdatedAt        time.Time
	Turns            int
	ToolCalls        int
	LastPromptTokens int
	TotalUsage       llm.Usage
	HasUsage         bool
}

type SessionSummary struct {
	ID       string
	Model    string
	ModTime  time.Time
	Messages int
	Preview  string
}

type Recorder struct {
	mu            sync.Mutex
	dir           string
	sessionID     string
	secret        string
	model         string
	workdir       string
	root          *os.Root
	file          *os.File
	headerWritten bool
}

func DefaultDir() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "lazzerex-harness", "sessions"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", "lazzerex-harness", "sessions"), nil
}

func ValidateSessionID(id string) error {
	if len(id) == 0 || len(id) > MaxSessionIDLen {
		return fmt.Errorf("invalid session ID length (must be 1-%d chars)", MaxSessionIDLen)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if (i == 0 || i == len(id)-1) && !isAlphaNum {
			return fmt.Errorf("invalid session ID %q: must start and end with alphanumeric character", id)
		}
		if !isAlphaNum && c != '-' {
			return fmt.Errorf("invalid session ID %q: only letters, digits, and '-' are allowed", id)
		}
	}
	return nil
}

func ValidateTraceDirOutsideWorkdir(traceDir, workdir string) error {
	if strings.TrimSpace(traceDir) == "" || strings.TrimSpace(workdir) == "" {
		return nil
	}
	realTrace, err := resolveCanonicalPath(traceDir)
	if err != nil {
		return fmt.Errorf("resolve trace directory: %w", err)
	}
	realWork, err := resolveCanonicalPath(workdir)
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	rel, err := filepath.Rel(realWork, realTrace)
	if err != nil {
		return nil
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return errors.New("trace directory must not be inside working directory")
	}
	return nil
}

func resolveCanonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, tail...)
			return filepath.Join(parts...), nil
		}
	}
}

func NewSessionID() (string, error) {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate session ID: %w", err)
	}
	return fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102-150405"), hex.EncodeToString(raw[:])), nil
}

func ensureSecureDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat trace directory: %w", err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create trace directory: %w", err)
		}
		info, err = os.Lstat(dir)
		if err != nil {
			return fmt.Errorf("stat trace directory: %w", err)
		}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("trace directory must not be a symlink")
	}
	if !info.IsDir() {
		return errors.New("trace directory path is not a directory")
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("restrict trace directory permissions: %w", err)
		}
	}
	return nil
}

func openSecureDirRoot(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("trace directory must not be a symlink")
	}
	if !info.IsDir() {
		return nil, errors.New("trace directory path is not a directory")
	}
	return os.OpenRoot(dir)
}

func NewRecorder(dir, sessionID, model, workdir, secret string) (*Recorder, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("trace directory must not be empty")
	}
	if sessionID == "" {
		var err error
		sessionID, err = NewSessionID()
		if err != nil {
			return nil, err
		}
	}
	if err := ValidateSessionID(sessionID); err != nil {
		return nil, err
	}
	if err := ensureSecureDir(dir); err != nil {
		return nil, err
	}
	root, err := openSecureDirRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open trace directory: %w", err)
	}
	return &Recorder{
		dir:       dir,
		sessionID: sessionID,
		secret:    secret,
		model:     model,
		workdir:   workdir,
		root:      root,
	}, nil
}

func (r *Recorder) Dir() string {
	if r == nil {
		return ""
	}
	return r.dir
}

func (r *Recorder) SessionID() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessionID
}

func (r *Recorder) SwitchSession(id string) error {
	if r == nil {
		return errors.New("tracer is disabled")
	}
	if err := ValidateSessionID(id); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file != nil {
		_ = r.file.Close()
		r.file = nil
	}
	r.sessionID = id
	r.headerWritten = true
	return nil
}

func (r *Recorder) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var firstErr error
	if r.file != nil {
		if err := r.file.Close(); err != nil {
			firstErr = err
		}
		r.file = nil
	}
	if r.root != nil {
		if err := r.root.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		r.root = nil
	}
	return firstErr
}

func (r *Recorder) Record(ev Event) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.root == nil {
		return errors.New("tracer is closed")
	}
	if err := r.ensureFileLocked(); err != nil {
		return err
	}
	if !r.headerWritten && ev.Type != EventSessionStart {
		header := Event{
			Timestamp: time.Now().UTC(),
			Type:      EventSessionStart,
			SessionID: r.sessionID,
			Model:     r.model,
			Workdir:   r.workdir,
		}
		if err := r.writeEventLocked(header); err != nil {
			return err
		}
		r.headerWritten = true
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if ev.SessionID == "" {
		ev.SessionID = r.sessionID
	}
	if err := r.writeEventLocked(ev); err != nil {
		return err
	}
	if ev.Type == EventSessionStart {
		r.headerWritten = true
	}
	return nil
}

func (r *Recorder) ensureFileLocked() error {
	if r.file != nil {
		return nil
	}
	name := r.sessionID + ".jsonl"
	f, err := r.root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open trace file: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("stat trace file: %w", err)
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return errors.New("trace target must be a regular file")
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return fmt.Errorf("restrict trace file permissions: %w", err)
		}
	}
	r.file = f
	return nil
}

func (r *Recorder) writeEventLocked(ev Event) error {
	safeEv := redactEvent(ev, r.secret)
	data, err := json.Marshal(safeEv)
	if err != nil {
		return fmt.Errorf("marshal trace event: %w", err)
	}
	line := llm.RedactText(string(data), r.secret) + "\n"
	if _, err := io.WriteString(r.file, line); err != nil {
		return fmt.Errorf("write trace event: %w", err)
	}
	return nil
}

func redactEvent(ev Event, secret string) Event {
	if secret == "" {
		return ev
	}
	ev.Workdir = llm.RedactText(ev.Workdir, secret)
	ev.Error = llm.RedactText(ev.Error, secret)
	if ev.Message != nil {
		m := redactMessage(*ev.Message, secret)
		ev.Message = &m
	}
	if len(ev.History) > 0 {
		out := make([]llm.Message, len(ev.History))
		for i, m := range ev.History {
			out[i] = redactMessage(m, secret)
		}
		ev.History = out
	}
	return ev
}

func redactMessage(msg llm.Message, secret string) llm.Message {
	if len(msg.Parts) == 0 {
		return msg
	}
	parts := make([]llm.Part, len(msg.Parts))
	for i, p := range msg.Parts {
		p.Text = llm.RedactText(p.Text, secret)
		if p.ToolCall != nil {
			tc := *p.ToolCall
			if len(tc.Args) > 0 {
				args := make(map[string]any, len(tc.Args))
				for k, v := range tc.Args {
					args[k] = redactAny(v, secret)
				}
				tc.Args = args
			}
			p.ToolCall = &tc
		}
		if p.ToolResult != nil {
			tr := *p.ToolResult
			tr.Output = llm.RedactText(tr.Output, secret)
			p.ToolResult = &tr
		}
		parts[i] = p
	}
	msg.Parts = parts
	return msg
}

func redactAny(v any, secret string) any {
	switch val := v.(type) {
	case string:
		return llm.RedactText(val, secret)
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = redactAny(item, secret)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = redactAny(item, secret)
		}
		return out
	default:
		return v
	}
}
