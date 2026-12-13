// Command easyims-chfgw is the IMS charging gateway: a Diameter Ro server
// for the S-CSCF and the SMSC that charges against a 5G CHF over
// Nchf_ConvergedCharging.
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

	"github.com/paulmataruso/easyims/internal/chfgw"
	"github.com/paulmataruso/easyims/internal/version"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main without the process exit, for tests.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("easyims-chfgw", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", chfgw.DefaultPath, "configuration file")
	check := fs.Bool("check", false, "validate the configuration and exit")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, version.Version, version.Commit)
		return 0
	}
	cfg, err := chfgw.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(stderr, "easyims-chfgw:", err)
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
	log.Info("starting", "version", version.Version, "diameter", cfg.Diameter.Listen, "origin_host", cfg.Diameter.OriginHost)
	if err := chfgw.Run(ctx, cfg, log); err != nil {
		log.Error("stopped", "err", err)
		return 1
	}
	log.Info("stopped")
	return 0
}
