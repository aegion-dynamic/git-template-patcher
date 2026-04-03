package main

import (
	"context"
	"fmt"
	"os"

	"github.com/alecthomas/kong"

	"github.com/aegion-dynamic/git-template-patcher/internal/patcher"
)

type CLI struct {
	Template string `help:"Git template repository URL or local path (git repo). URL triggers cloning." required:""`
	Project  string `help:"Active project repo root path. If omitted, uses the current directory." default:"."`

	Workdir      string `help:"Directory to clone template URLs into (default: system temp)."`
	BranchPrefix string `help:"Prefix for the created patch branch." default:"template-patch-"`
	KeepWorkdir  bool   `help:"Keep temporary working directories."`
}

func main() {
	ctx := context.Background()

	var cli CLI
	kctx := kong.Parse(&cli,
		kong.Name("git-template-patcher"),
		kong.UsageOnError(),
	)

	_ = kctx

	if err := patcher.Run(ctx, patcher.RunOptions{
		TemplateInput: cli.Template,
		ActiveProject: cli.Project,
		Workdir:       cli.Workdir,
		BranchPrefix:  cli.BranchPrefix,
		KeepWorkdir:   cli.KeepWorkdir,
	}); err != nil {
		// Kong already prints parsing errors; keep runtime failures concise.
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
