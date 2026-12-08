package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
)

const (
	DefaultWorkdir          = "./workspace"
	DefaultMaxSteps         = 15
	DefaultMaxContextTokens = 64000
	DefaultSandbox          = "auto"
	DefaultEnvFile          = ".env"
	MaxEnvFileBytes         = 64 * 1024
)

var allowedEnvKeys = map[string]bool{
	"GEMINI_API_KEY":           true,
	"GEMINI_MODELS":            true,
	"AGENT_WORKDIR":            true,
	"AGENT_MAX_STEPS":          true,
	"AGENT_MAX_CONTEXT_TOKENS": true,
	"AGENT_SANDBOX":            true,
	"AGENT_TRACE_DIR":          true,
}

type Config struct {
	APIKey           string
	Model            string
	Models           []string
	Workdir          string
	MaxSteps         int
	MaxContextTokens int
	Sandbox          string
	TraceDir         string
}

func LoadDotEnv(path string) (map[string]string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file", path)
	}
	if info.Size() > MaxEnvFileBytes {
		return nil, fmt.Errorf("%s exceeds %d byte limit", path, MaxEnvFileBytes)
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()

	openedInfo, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if !os.SameFile(info, openedInfo) {
		return nil, fmt.Errorf("%s changed during open", path)
	}

	data, err := io.ReadAll(io.LimitReader(file, MaxEnvFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > MaxEnvFileBytes {
		return nil, fmt.Errorf("%s exceeds %d byte limit", path, MaxEnvFileBytes)
	}

	return parseDotEnv(path, string(data))
}

func parseDotEnv(path, content string) (map[string]string, error) {
	values := make(map[string]string)
	lines := strings.Split(content, "\n")

	for i, rawLine := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}

		key, rawVal, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s line %d: expected KEY=VALUE", path, i+1)
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf("%s line %d: empty key", path, i+1)
		}
		if !allowedEnvKeys[key] {
			continue
		}

		values[key] = unquoteEnvValue(strings.TrimSpace(rawVal))
	}

	return values, nil
}

func unquoteEnvValue(value string) string {
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') ||
			(value[0] == '\'' && value[len(value)-1] == '\'') {
			return value[1 : len(value)-1]
		}
	}
	return value
}

func lookupValue(key string, dotEnv map[string]string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return strings.TrimSpace(dotEnv[key])
}

func Load(envFile string) (Config, error) {
	dotEnv, err := LoadDotEnv(envFile)
	if err != nil {
		return Config{}, err
	}

	apiKey := lookupValue("GEMINI_API_KEY", dotEnv)
	if apiKey == "" {
		return Config{}, errors.New("GEMINI_API_KEY is not set; set it in your environment or .env")
	}

	rawModels := lookupValue("GEMINI_MODELS", dotEnv)
	if rawModels == "" {
		return Config{}, errors.New("GEMINI_MODELS is not set; set a comma-separated list of Gemini models in your environment or .env")
	}
	models, err := llm.ParseModelList(rawModels)
	if err != nil {
		return Config{}, fmt.Errorf("GEMINI_MODELS: %w", err)
	}
	model := models[0]

	workdir := lookupValue("AGENT_WORKDIR", dotEnv)
	if workdir == "" {
		workdir = DefaultWorkdir
	}

	maxSteps := DefaultMaxSteps
	if raw := lookupValue("AGENT_MAX_STEPS", dotEnv); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return Config{}, fmt.Errorf("AGENT_MAX_STEPS must be a positive integer, got %q", raw)
		}
		maxSteps = parsed
	}

	maxContextTokens := DefaultMaxContextTokens
	if raw := lookupValue("AGENT_MAX_CONTEXT_TOKENS", dotEnv); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return Config{}, fmt.Errorf("AGENT_MAX_CONTEXT_TOKENS must be a positive integer, got %q", raw)
		}
		maxContextTokens = parsed
	}

	sandboxMode := DefaultSandbox
	if raw := lookupValue("AGENT_SANDBOX", dotEnv); raw != "" {
		lower := strings.ToLower(raw)
		switch lower {
		case "auto", "bwrap", "landlock", "off":
			sandboxMode = lower
		default:
			return Config{}, fmt.Errorf("AGENT_SANDBOX must be auto, bwrap, landlock, or off, got %q", raw)
		}
	}

	traceDir := lookupValue("AGENT_TRACE_DIR", dotEnv)

	return Config{
		APIKey:           apiKey,
		Model:            model,
		Models:           models,
		Workdir:          workdir,
		MaxSteps:         maxSteps,
		MaxContextTokens: maxContextTokens,
		Sandbox:          sandboxMode,
		TraceDir:         traceDir,
	}, nil
}
