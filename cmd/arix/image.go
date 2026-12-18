package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/CosminMilica/arix/internal/gitx"
	"github.com/CosminMilica/arix/internal/image"
)

func imageCmd(dir string, repo gitx.Repo, args []string, stdout, stderr io.Writer) error {
	const use = "image build <name> <platform> | image publish <name> | image tag <name>, each with [--plan plan.json]"
	if len(args) == 0 {
		return usageError{use}
	}
	fs := flag.NewFlagSet("image", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	planFile := fs.String("plan", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return usageError{use}
	}
	want := map[string]int{"build": 2, "publish": 1, "tag": 1}[args[0]]
	if want == 0 || fs.NArg() != want {
		return usageError{use}
	}
	p, _, err := loadPlan(dir, repo, *planFile, stderr)
	if err != nil {
		return err
	}
	img, err := p.Image(fs.Arg(0))
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	t := &image.Tool{Root: dir, Stdout: stdout, Stderr: stderr}
	switch args[0] {
	case "build":
		return t.Build(ctx, img, fs.Arg(1))
	case "publish":
		_, err := t.Publish(ctx, img)
		return err
	default:
		return t.Tag(ctx, img)
	}
}

func chartCmd(dir string, repo gitx.Repo, args []string, stdout, stderr io.Writer) error {
	const use = "chart publish [--plan plan.json] <name>"
	fs := flag.NewFlagSet("chart", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	planFile := fs.String("plan", "", "")
	if len(args) == 0 || args[0] != "publish" || fs.Parse(args[1:]) != nil || fs.NArg() != 1 {
		return usageError{use}
	}
	p, _, err := loadPlan(dir, repo, *planFile, stderr)
	if err != nil {
		return err
	}
	if p.Version == "" {
		return fmt.Errorf("charts are published only by a release")
	}
	c, err := p.Chart(fs.Arg(0))
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	_, err = (&image.Tool{Root: dir, Stdout: stdout, Stderr: stderr}).PublishChart(ctx, c, p.Version)
	return err
}
