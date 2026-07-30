package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/readiness"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
	"github.com/spf13/cobra"
)

type waitReadyOptions struct {
	timeout   time.Duration
	interval  time.Duration
	stableFor time.Duration
	output    string
}

func waitReadyCmd() *cobra.Command {
	return newWaitReadyCmd(status.Collect)
}

func newWaitReadyCmd(collect readiness.Collector) *cobra.Command {
	options := waitReadyOptions{}
	cmd := &cobra.Command{
		Use:          "wait-ready",
		Short:        "Wait until overall time synchronization health is stable",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWaitReady(cmd, collect, options)
		},
	}
	cmd.Flags().DurationVar(&options.timeout, "timeout", 2*time.Minute, "maximum readiness wait; zero waits indefinitely")
	cmd.Flags().DurationVar(&options.interval, "interval", readiness.DefaultInterval, "status polling interval")
	cmd.Flags().DurationVar(&options.stableFor, "stable-for", readiness.DefaultStableFor, "required continuous healthy duration")
	cmd.Flags().StringVarP(&options.output, "output", "o", "plain", "Output format: plain or json")
	return cmd
}

func runWaitReady(cmd *cobra.Command, collect readiness.Collector, options waitReadyOptions) error {
	if options.timeout < 0 {
		return fmt.Errorf("timeout must be zero or greater")
	}
	output := strings.ToLower(strings.TrimSpace(options.output))
	if output != "plain" && output != "json" {
		return fmt.Errorf("invalid --output %q: choose plain or json", options.output)
	}

	ctx, stopSignals := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	cancel := func() {}
	if options.timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, options.timeout)
	}
	defer cancel()

	snapshot, err := readiness.Wait(ctx, collect, readiness.Options{
		Interval:  options.interval,
		StableFor: options.stableFor,
	})
	if output == "json" && (err == nil || snapshot.SchemaVersion != "") {
		data, err := json.MarshalIndent(snapshot, "", "  ")
		if err != nil {
			return fmt.Errorf("encode readiness JSON: %w", err)
		}
		if _, writeErr := fmt.Fprintf(cmd.OutOrStdout(), "%s\n", data); writeErr != nil {
			return writeErr
		}
	}
	if err != nil {
		return fmt.Errorf("time synchronization readiness wait failed: %w", err)
	}
	if output == "json" {
		return nil
	}

	_, err = fmt.Fprintf(
		cmd.OutOrStdout(),
		"Time synchronization ready: overall=%s stable_for=%s observed_at=%s\n",
		snapshot.Health,
		snapshot.StableFor,
		snapshot.ObservedAt.Format(time.RFC3339Nano),
	)
	return err
}
