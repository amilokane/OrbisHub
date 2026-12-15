package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/orbishub/orbishub/internal/agent"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/tuning"
	"github.com/orbishub/orbishub/internal/updater"
	"github.com/orbishub/orbishub/internal/version"
)

func main() {
	if e := run(); e != nil {
		log.Fatal(e)
	}
	if updater.RestartNeeded() {
		os.Exit(updater.RestartExitCode)
	}
}
func run() error {
	if len(os.Args) < 2 {
		return errors.New("usage: orbishub hub|agent|version|tuning-helper")
	}
	if os.Args[1] == "-h" || os.Args[1] == "--help" || os.Args[1] == "help" {
		fmt.Println("usage: orbishub hub|agent|version|tuning-helper")
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	args := os.Args[2:]
	switch os.Args[1] {
	case "acme-issue":
		return runACMEIssue()
	case "tuning-helper":
		return tuning.Serve(ctx, args)
	case "version":
		fmt.Printf("%s commit=%s built=%s\n", version.Version, version.Commit, version.BuildTime)
		return nil
	case "agent":
		cfg, e := config.LoadAgent(args)
		if e != nil {
			return e
		}
		sup := agent.NewMultiKernelSupervisor(cfg.DataDir)
		defer sup.Close()
		return (&agent.Client{Config: cfg, Supervisor: sup, Handler: sup.Handle, RuntimeStatus: sup.Status, OnRestart: stop}).Run(ctx)
	case "hub":
		return runHub(ctx, stop, args)
	default:
		return errors.New("unknown subcommand")
	}
}
