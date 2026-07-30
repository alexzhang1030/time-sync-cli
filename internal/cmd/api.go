package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	timesyncapi "github.com/alexzhang1030/time-sync-cli/internal/api"
	"github.com/alexzhang1030/time-sync-cli/internal/readiness"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
	"github.com/spf13/cobra"
)

const defaultAPIListenAddress = "127.0.0.1:8080"

type apiCommandOptions struct {
	listen          string
	allowRemote     bool
	unixSocket      string
	unixSocketMode  string
	unixSocketGroup string
	interval        time.Duration
	stableFor       time.Duration
	heartbeat       time.Duration
	maxEventClients int
	replayCapacity  int
}

func apiCmd() *cobra.Command {
	return newAPICmd(status.Collect)
}

func newAPICmd(collect readiness.Collector) *cobra.Command {
	options := apiCommandOptions{}
	cmd := &cobra.Command{
		Use:          "api",
		Short:        "Serve read-only status, readiness, and transition events over HTTP",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runAPI(ctx, cmd, collect, options)
		},
	}
	cmd.Flags().StringVar(&options.listen, "listen", defaultAPIListenAddress, "HTTP listen address")
	cmd.Flags().BoolVar(&options.allowRemote, "allow-remote", false, "allow an HTTP listener beyond the local host")
	cmd.Flags().StringVar(&options.unixSocket, "unix-socket", "", "serve HTTP over this Unix socket")
	cmd.Flags().StringVar(&options.unixSocketMode, "unix-socket-mode", "0660", "Unix socket permission mode")
	cmd.Flags().StringVar(&options.unixSocketGroup, "unix-socket-group", "", "Unix socket group name")
	cmd.Flags().DurationVar(&options.interval, "interval", readiness.DefaultInterval, "status polling interval")
	cmd.Flags().DurationVar(&options.stableFor, "stable-for", readiness.DefaultStableFor, "required continuous healthy duration")
	cmd.Flags().DurationVar(&options.heartbeat, "event-heartbeat", timesyncapi.DefaultHeartbeat, "SSE keepalive interval")
	cmd.Flags().IntVar(&options.maxEventClients, "max-event-clients", timesyncapi.DefaultMaxEventClients, "maximum concurrent SSE clients")
	cmd.Flags().IntVar(&options.replayCapacity, "event-replay-capacity", timesyncapi.DefaultReplayCapacity, "number of readiness transitions retained for reconnects")
	cmd.MarkFlagsMutuallyExclusive("listen", "unix-socket")
	return cmd
}

func runAPI(ctx context.Context, cmd *cobra.Command, collect readiness.Collector, options apiCommandOptions) error {
	apiServer, err := timesyncapi.New(collect, timesyncapi.Options{
		PollInterval:    options.interval,
		StableFor:       options.stableFor,
		Heartbeat:       options.heartbeat,
		MaxEventClients: options.maxEventClients,
		ReplayCapacity:  options.replayCapacity,
		Logger: slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{
			Level: slog.LevelInfo,
		})),
	})
	if err != nil {
		return fmt.Errorf("configure time synchronization API: %w", err)
	}

	listener, endpoint, cleanup, err := openAPIListener(ctx, options)
	if err != nil {
		return err
	}
	defer listener.Close()
	defer cleanup()

	serverCtx, cancelServer := context.WithCancel(ctx)
	defer cancelServer()
	apiServer.Start(serverCtx)
	httpServer := &http.Server{
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		BaseContext: func(net.Listener) context.Context {
			return serverCtx
		},
	}

	fmt.Fprintf(
		cmd.OutOrStdout(),
		"Time synchronization API listening on %s (status=/v1/status readiness=/v1/readiness events=/v1/events metrics=/metrics)\n",
		endpoint,
	)

	serveResult := make(chan error, 1)
	go func() {
		serveResult <- httpServer.Serve(listener)
	}()

	select {
	case serveErr := <-serveResult:
		cancelServer()
		if errors.Is(serveErr, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve time synchronization API: %w", serveErr)
	case <-ctx.Done():
		cancelServer()
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelShutdown()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shut down time synchronization API: %w", err)
		}
		serveErr := <-serveResult
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("serve time synchronization API: %w", serveErr)
		}
		return nil
	}
}

func validateAPIListenAddress(address string, allowRemote bool) error {
	host, port, err := net.SplitHostPort(strings.TrimSpace(address))
	if err != nil {
		return fmt.Errorf("invalid API listen address %q: %w", address, err)
	}
	if strings.TrimSpace(port) == "" {
		return fmt.Errorf("invalid API listen address %q: port is required", address)
	}
	if apiHostIsLoopback(host) || allowRemote {
		return nil
	}
	return fmt.Errorf("API listen address %q reaches beyond the local host; use --allow-remote with an authenticated TLS proxy", address)
}

func apiHostIsLoopback(host string) bool {
	if strings.EqualFold(strings.TrimSpace(host), "localhost") {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}
