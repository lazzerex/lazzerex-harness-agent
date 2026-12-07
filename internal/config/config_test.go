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
	t.Setenv("GEMINI_MODEL", "")
	t.Setenv("AGENT_WORKDIR", "")
	t.Setenv("AGENT_MAX_STEPS", "")
	t.Setenv("AGENT_MAX_CONTEXT_TOKENS", "")
	t.Setenv("AGENT_SANDBOX", "")
}

func TestLoadMissingAPIKey(t *testing.T) {
	clearConfigEnv(t)
	missingFile := filepath.Join(t.TempDir(), ".env")

	_, err := Load(missingFile)
	if err == nil {
		t.Fatal("expected error when GEMINI_API_KEY is missing, got nil")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-key")
	missingFile := filepath.Join(t.TempDir(), ".env")

	cfg, err := Load(missingFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.APIKey != "test-key" {
		t.Fatalf("expected APIKey to match env var")
	}
	if cfg.Model != DefaultModel {
		t.Fatalf("Model = %q, want %q", cfg.Model, DefaultModel)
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
	t.Setenv("GEMINI_MODEL", "gemini-3.8-flash")
	t.Setenv("AGENT_WORKDIR", "./custom")
	t.Setenv("AGENT_MAX_STEPS", "7")
	t.Setenv("AGENT_MAX_CONTEXT_TOKENS", "32000")
	t.Setenv("AGENT_SANDBOX", "landlock")
	missingFile := filepath.Join(t.TempDir(), ".env")

	cfg, err := Load(missingFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Model != "gemini-3.8-flash" {
		t.Fatalf("Model = %q, want %q", cfg.Model, "gemini-3.8-flash")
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
}

func TestLoadInvalidSandbox(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-key")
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
	content := "# comment\nGEMINI_API_KEY=\"from-dotenv\"\nexport GEMINI_MODEL='gemini-3.8-flash'\nAGENT_WORKDIR=./sandbox\nAGENT_MAX_STEPS=9\nPATH=/evil\n"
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
	if cfg.Model != "gemini-3.8-flash" {
		t.Fatalf("Model = %q, want %q", cfg.Model, "gemini-3.8-flash")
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
	content := "GEMINI_API_KEY=from-dotenv\nGEMINI_MODEL=gemini-3.8-flash\nAGENT_MAX_STEPS=5\n"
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
	if cfg.Model != "gemini-3.8-flash" {
		t.Fatalf("Model = %q, want %q", cfg.Model, "gemini-3.8-flash")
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
