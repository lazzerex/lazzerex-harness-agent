package main

import (
	"context"
	"fmt"
	"os"

	"github.com/lazzerex/lazzerex-harness-agent/internal/agent"
	"github.com/lazzerex/lazzerex-harness-agent/internal/config"
	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

func main() {
	cfg, err := config.Load(config.DefaultEnvFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if err := sandbox.EnsureWorkdir(cfg.Workdir, config.DefaultWorkdir); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	ctx := context.Background()
	client, err := llm.NewClient(ctx, cfg.APIKey, cfg.Model)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	ag := &agent.Agent{
		Generate:         client.Generate,
		GetModel:         client.Model,
		SetModel:         client.SetModel,
		Model:            cfg.Model,
		Workdir:          cfg.Workdir,
		MaxSteps:         cfg.MaxSteps,
		MaxContextTokens: cfg.MaxContextTokens,
		APIKey:           cfg.APIKey,
		Outputs:          tools.NewOutputStore(),
		Checkpoints:      &agent.CheckpointStack{},
	}

	theme := ui.NewTheme(os.Stdout)
	ui.RenderBanner(os.Stdout, theme, cfg.Model, cfg.Workdir, cfg.MaxSteps)

	if err := agent.RunChatLoop(ctx, ag, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
