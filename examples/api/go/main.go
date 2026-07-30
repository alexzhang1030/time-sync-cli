package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/alexzhang1030/time-sync-cli/pkg/timesyncclient"
)

func main() {
	baseURL := flag.String("base-url", "", "TCP API base URL, such as http://127.0.0.1:8080")
	socketPath := flag.String("unix-socket", "/run/timesync/api.sock", "Unix socket path")
	flag.Parse()

	client, err := newClient(*baseURL, *socketPath)
	exitOnError(err)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	snapshot, err := client.Readiness(ctx)
	exitOnError(err)
	printJSON(snapshot)

	stream, err := client.Events(ctx, "")
	exitOnError(err)
	defer stream.Close()
	for {
		event, err := stream.Next()
		exitOnError(err)
		printJSON(event)
	}
}

func newClient(baseURL, socketPath string) (*timesyncclient.Client, error) {
	if baseURL != "" {
		return timesyncclient.New(baseURL)
	}
	return timesyncclient.NewUnix(socketPath)
}

func printJSON(value any) {
	if err := json.NewEncoder(os.Stdout).Encode(value); err != nil {
		exitOnError(err)
	}
}

func exitOnError(err error) {
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
