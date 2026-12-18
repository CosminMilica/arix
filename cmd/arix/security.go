package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"

	"github.com/CosminMilica/arix/internal/config"
	"github.com/CosminMilica/arix/internal/gitx"
	"github.com/CosminMilica/arix/internal/project"
	"github.com/CosminMilica/arix/internal/security"
)

func securityCmd(dir string, repo gitx.Repo, args []string, stdout, stderr io.Writer) error {
	const use = "security scan <scanner> | security summary <scanner>..."
	if len(args) < 2 || (args[0] == "scan" && len(args) != 2) {
		return usageError{use}
	}
	switch args[0] {
	case "summary":
		return security.Summary(dir, args[1:])
	case "scan":
	default:
		return usageError{use}
	}
	cfg, err := config.Load(dir)
	if err != nil {
		return err
	}
	units, err := project.Resolve(dir, cfg)
	if err != nil {
		return err
	}
	p, _, err := loadPlan(dir, repo, "", stderr)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	s := &security.Scan{Root: dir, Config: cfg, Units: units, Base: p.Base, Head: p.Head, Stdout: stdout, Stderr: stderr}
	if err := s.Run(ctx, args[1]); errors.Is(err, security.ErrFindings) {
		return errFailed
	} else if err != nil {
		return err
	}
	return nil
}
