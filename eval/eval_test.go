package eval

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/lazzerex/lazzerex-harness-agent/internal/config"
	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
)

func TestOfflineEvalSuite(t *testing.T) {
	tasks := DefaultTasks()
	results := RunSuite(
		context.Background(),
		t.TempDir(),
		tasks,
		func(task Task) llm.Provider { return task.MockProvider() },
		sandbox.Executor{},
	)

	scorecard := FormatScorecard(results)
	t.Log("\n" + scorecard)

	for _, r := range results {
		if !r.Pass {
			t.Errorf("eval task %q failed: %v", r.Task, r.Err)
		}
	}
	if !strings.Contains(scorecard, "summary: 6/6 passed") {
		t.Fatalf("unexpected scorecard summary:\n%s", scorecard)
	}
}

func TestLiveEvalSuite(t *testing.T) {
	if os.Getenv("LAZZEREX_LIVE_EVAL") != "1" {
		t.Skip("set LAZZEREX_LIVE_EVAL=1 to run live model evaluation")
	}

	envFile := os.Getenv("AGENT_ENV_FILE")
	if envFile == "" {
		envFile = "../.env"
	}
	cfg, err := config.Load(envFile)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	execCfg, err := sandbox.DetectExecutor(cfg.Sandbox)
	if err != nil {
		t.Fatalf("detect sandbox: %v", err)
	}
	ctx := context.Background()
	client, err := llm.NewClient(ctx, cfg.APIKey, cfg.Models)
	if err != nil {
		t.Fatalf("create llm client: %v", err)
	}

	results := RunSuite(
		ctx,
		t.TempDir(),
		DefaultTasks(),
		func(_ Task) llm.Provider { return client },
		execCfg,
	)
	scorecard := FormatScorecard(results)
	t.Log("\n" + scorecard)

	for _, r := range results {
		if !r.Pass {
			t.Errorf("live eval task %q failed: %v", r.Task, r.Err)
		}
	}
}
