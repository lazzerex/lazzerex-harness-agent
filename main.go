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
	if sandbox.MaybeRunLandlockHelper(os.Args) {
		return
	}

	cfg, err := config.Load(config.DefaultEnvFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if err := sandbox.EnsureWorkdir(cfg.Workdir, config.DefaultWorkdir); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	execCfg, err := sandbox.DetectExecutor(cfg.Sandbox)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	ctx := context.Background()
	client, err := llm.NewClient(ctx, cfg.APIKey, cfg.Models)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	ag := &agent.Agent{
		Generate:         client.Generate,
		GetModel:         client.Model,
		SetModel:         client.SetModel,
		GetModels:        client.Models,
		Model:            cfg.Model,
		Workdir:          cfg.Workdir,
		MaxSteps:         cfg.MaxSteps,
		MaxContextTokens: cfg.MaxContextTokens,
		APIKey:           cfg.APIKey,
		Outputs:          tools.NewOutputStore(),
		Checkpoints:      &agent.CheckpointStack{},
		Sandbox:          execCfg,
	}

	theme := ui.NewTheme(os.Stdout)
	ui.RenderBanner(os.Stdout, theme, cfg.Model, cfg.Workdir, execCfg.ActiveBackend(), cfg.MaxSteps)
	if execCfg.Warning != "" {
		fmt.Fprintf(os.Stdout, "%s %s\n", theme.Bold(theme.Yellow("Warning:")), execCfg.Warning)
	}

	if err := agent.RunChatLoop(ctx, ag, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
