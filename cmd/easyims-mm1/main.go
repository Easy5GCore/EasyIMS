// Command easyims-mm1 is the MMS phone gateway (MM1) of EasyIMS's MMS service: the
// UE-facing HTTP listener that identifies the sender of each multimedia
// message, applies the limits and forwards to the MMSC on loopback
// (ADR-0030).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/paulmataruso/easyims/internal/mm1"
	"github.com/paulmataruso/easyims/internal/version"
)

// defaultPath is where EasyIMS writes the configuration.
const defaultPath = "/etc/easyims-mm1/mm1.yaml"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main without the process exit, for tests.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("easyims-mm1", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", defaultPath, "configuration file")
	check := fs.Bool("check", false, "validate the configuration and exit")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, version.Version, version.Commit)
		return 0
	}
	cfg, err := mm1.Parse(*cfgPath)
	if err != nil {
		fmt.Fprintln(stderr, "easyims-mm1:", err)
		return 2
	}
	if *check {
		fmt.Fprintln(stdout, "configuration OK")
		return 0
	}
	var level slog.Level
	_ = level.UnmarshalText([]byte(cfg.Log.Level))
	log := slog.New(slog.NewTextHandler(stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Info("starting", "version", version.Version, "listen", cfg.Listen, "identity", cfg.Identity.Mode)
	if err := mm1.Run(ctx, cfg, version.Version, log); err != nil {
		log.Error("stopped", "err", err)
		return 1
	}
	log.Info("stopped")
	return 0
}
