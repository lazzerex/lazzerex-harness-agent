package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearConfigEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GEMINI_MODELS", "")
	t.Setenv("AGENT_WORKDIR", "")
	t.Setenv("AGENT_MAX_STEPS", "")
	t.Setenv("AGENT_MAX_CONTEXT_TOKENS", "")
	t.Setenv("AGENT_SANDBOX", "")
	t.Setenv("AGENT_TRACE_DIR", "")
}

func TestLoadMissingAPIKey(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("GEMINI_MODELS", "model-a,model-b")
	missingFile := filepath.Join(t.TempDir(), ".env")

	_, err := Load(missingFile)
	if err == nil {
		t.Fatal("expected error when GEMINI_API_KEY is missing, got nil")
	}
}

func TestLoadMissingOrInvalidModels(t *testing.T) {
	missingFile := filepath.Join(t.TempDir(), ".env")
	for _, raw := range []string{"", "   ", ",,,", "../evil", "bad/model", "model?x=1"} {
		t.Run(raw, func(t *testing.T) {
			clearConfigEnv(t)
			t.Setenv("GEMINI_API_KEY", "test-key")
			t.Setenv("GEMINI_MODELS", raw)

			if _, err := Load(missingFile); err == nil {
				t.Fatalf("expected error for GEMINI_MODELS=%q, got nil", raw)
			}
		})
	}
}

func TestLoadDefaults(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("GEMINI_MODELS", "model-a, model-b, model-a")
	missingFile := filepath.Join(t.TempDir(), ".env")

	cfg, err := Load(missingFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.APIKey != "test-key" {
		t.Fatalf("expected APIKey to match env var")
	}
	if cfg.Model != "model-a" {
		t.Fatalf("Model = %q, want model-a", cfg.Model)
	}
	if len(cfg.Models) != 2 || cfg.Models[0] != "model-a" || cfg.Models[1] != "model-b" {
		t.Fatalf("Models = %v, want [model-a model-b]", cfg.Models)
	}
	if cfg.Workdir != DefaultWorkdir {
		t.Fatalf("Workdir = %q, want %q", cfg.Workdir, DefaultWorkdir)
	}
	if cfg.MaxSteps != DefaultMaxSteps {
		t.Fatalf("MaxSteps = %d, want %d", cfg.MaxSteps, DefaultMaxSteps)
	}
	if cfg.MaxContextTokens != DefaultMaxContextTokens {
		t.Fatalf("MaxContextTokens = %d, want %d", cfg.MaxContextTokens, DefaultMaxContextTokens)
	}
	if cfg.Sandbox != DefaultSandbox {
		t.Fatalf("Sandbox = %q, want %q", cfg.Sandbox, DefaultSandbox)
	}
}

func TestLoadCustomValues(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("GEMINI_MODELS", "model-x,model-y")
	t.Setenv("AGENT_WORKDIR", "./custom")
	t.Setenv("AGENT_MAX_STEPS", "7")
	t.Setenv("AGENT_MAX_CONTEXT_TOKENS", "32000")
	t.Setenv("AGENT_SANDBOX", "landlock")
	t.Setenv("AGENT_TRACE_DIR", "/tmp/traces")
	missingFile := filepath.Join(t.TempDir(), ".env")

	cfg, err := Load(missingFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Model != "model-x" {
		t.Fatalf("Model = %q, want model-x", cfg.Model)
	}
	if len(cfg.Models) != 2 || cfg.Models[1] != "model-y" {
		t.Fatalf("Models = %v, want [model-x model-y]", cfg.Models)
	}
	if cfg.Workdir != "./custom" {
		t.Fatalf("Workdir = %q, want %q", cfg.Workdir, "./custom")
	}
	if cfg.MaxSteps != 7 {
		t.Fatalf("MaxSteps = %d, want 7", cfg.MaxSteps)
	}
	if cfg.MaxContextTokens != 32000 {
		t.Fatalf("MaxContextTokens = %d, want 32000", cfg.MaxContextTokens)
	}
	if cfg.Sandbox != "landlock" {
		t.Fatalf("Sandbox = %q, want landlock", cfg.Sandbox)
	}
	if cfg.TraceDir != "/tmp/traces" {
		t.Fatalf("TraceDir = %q, want /tmp/traces", cfg.TraceDir)
	}
}

func TestLoadInvalidSandbox(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("GEMINI_MODELS", "model-a")
	t.Setenv("AGENT_SANDBOX", "docker")
	missingFile := filepath.Join(t.TempDir(), ".env")

	if _, err := Load(missingFile); err == nil {
		t.Fatal("expected error for invalid AGENT_SANDBOX, got nil")
	}
}

func TestLoadInvalidMaxSteps(t *testing.T) {
	cases := []string{"0", "-3", "abc"}
	missingFile := filepath.Join(t.TempDir(), ".env")
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			clearConfigEnv(t)
			t.Setenv("GEMINI_API_KEY", "test-key")
			t.Setenv("GEMINI_MODELS", "model-a")
			t.Setenv("AGENT_MAX_STEPS", raw)

			if _, err := Load(missingFile); err == nil {
				t.Fatalf("expected error for AGENT_MAX_STEPS=%q, got nil", raw)
			}
		})
	}
}

func TestLoadFromDotEnv(t *testing.T) {
	clearConfigEnv(t)
	envFile := filepath.Join(t.TempDir(), ".env")
	content := "# comment\nGEMINI_API_KEY=\"from-dotenv\"\nexport GEMINI_MODELS='model-one,model-two'\nAGENT_WORKDIR=./sandbox\nAGENT_MAX_STEPS=9\nPATH=/evil\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.APIKey != "from-dotenv" {
		t.Fatalf("expected APIKey from .env")
	}
	if cfg.Model != "model-one" || len(cfg.Models) != 2 || cfg.Models[1] != "model-two" {
		t.Fatalf("Model=%q Models=%v, want model-one and [model-one model-two]", cfg.Model, cfg.Models)
	}
	if cfg.Workdir != "./sandbox" {
		t.Fatalf("Workdir = %q, want %q", cfg.Workdir, "./sandbox")
	}
	if cfg.MaxSteps != 9 {
		t.Fatalf("MaxSteps = %d, want 9", cfg.MaxSteps)
	}
	if os.Getenv("GEMINI_API_KEY") != "" {
		t.Fatalf("Load must not mutate process environment")
	}
}

func TestLoadShellOverridesDotEnv(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("GEMINI_API_KEY", "from-shell")
	t.Setenv("AGENT_MAX_STEPS", "20")

	envFile := filepath.Join(t.TempDir(), ".env")
	content := "GEMINI_API_KEY=from-dotenv\nGEMINI_MODELS=model-env-a,model-env-b\nAGENT_MAX_STEPS=5\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.APIKey != "from-shell" {
		t.Fatalf("expected shell GEMINI_API_KEY to override .env")
	}
	if cfg.Model != "model-env-a" || len(cfg.Models) != 2 {
		t.Fatalf("Model=%q Models=%v, want model-env-a and 2 models", cfg.Model, cfg.Models)
	}
	if cfg.MaxSteps != 20 {
		t.Fatalf("MaxSteps = %d, want 20", cfg.MaxSteps)
	}
}

func TestLoadDotEnvRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.env")
	link := filepath.Join(dir, ".env")
	if err := os.WriteFile(target, []byte("GEMINI_API_KEY=abc\n"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	if _, err := LoadDotEnv(link); err == nil {
		t.Fatal("expected error for symlink .env, got nil")
	}
}

func TestLoadDotEnvRejectsOversizedFile(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), ".env")
	oversized := strings.Repeat("a", MaxEnvFileBytes+1)
	if err := os.WriteFile(envFile, []byte(oversized), 0o600); err != nil {
		t.Fatalf("write oversized file: %v", err)
	}

	if _, err := LoadDotEnv(envFile); err == nil {
		t.Fatal("expected error for oversized .env, got nil")
	}
}

func TestLoadDotEnvMalformedDoesNotLeakSecret(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), ".env")
	secret := "SUPER_SECRET_TOKEN_12345"
	if err := os.WriteFile(envFile, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatalf("write malformed file: %v", err)
	}

	_, err := LoadDotEnv(envFile)
	if err == nil {
		t.Fatal("expected parse error, got nil")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error message leaked file content: %v", err)
	}
}
