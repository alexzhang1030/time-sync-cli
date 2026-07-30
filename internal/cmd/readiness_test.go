package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alexzhang1030/time-sync-cli/internal/readiness"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

func TestWaitReadyCommandReturnsJSON(t *testing.T) {
	command := newWaitReadyCmd(func() (*status.Report, error) {
		return readyStatusReport(), nil
	})
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetArgs([]string{"--stable-for=0", "--output=json"})

	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}

	var snapshot readiness.Snapshot
	if err := json.Unmarshal(output.Bytes(), &snapshot); err != nil {
		t.Fatalf("decode output: %v\n%s", err, output.String())
	}
	if !snapshot.Ready || snapshot.Health != status.HealthHealthy || snapshot.Status == nil {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

func TestWaitReadyCommandReturnsPlainConfirmation(t *testing.T) {
	command := newWaitReadyCmd(func() (*status.Report, error) {
		return readyStatusReport(), nil
	})
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetArgs([]string{"--stable-for=0"})

	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "overall=healthy stable_for=0s") {
		t.Fatalf("output = %q", output.String())
	}
}

func TestWaitReadyCommandTimesOutWithLastHealth(t *testing.T) {
	command := newWaitReadyCmd(func() (*status.Report, error) {
		report := readyStatusReport()
		report.Healthy = false
		report.Health.Overall = status.HealthDegraded
		return report, nil
	})
	command.SetContext(context.Background())
	command.SetArgs([]string{"--timeout=15ms", "--interval=1ms", "--stable-for=0"})

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "last overall health: degraded") {
		t.Fatalf("error = %v", err)
	}
}

func TestWaitReadyCommandReturnsLastJSONOnTimeout(t *testing.T) {
	command := newWaitReadyCmd(func() (*status.Report, error) {
		report := readyStatusReport()
		report.Healthy = false
		report.Health.Overall = status.HealthDegraded
		return report, nil
	})
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetContext(context.Background())
	command.SetArgs([]string{"--timeout=15ms", "--interval=1ms", "--stable-for=0", "--output=json"})

	err := command.Execute()
	if err == nil {
		t.Fatal("timeout returned success")
	}
	var snapshot readiness.Snapshot
	if decodeErr := json.Unmarshal(output.Bytes(), &snapshot); decodeErr != nil {
		t.Fatalf("decode output: %v\n%s", decodeErr, output.String())
	}
	if snapshot.Ready || snapshot.Health != status.HealthDegraded {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

func TestWaitReadyCommandValidatesOutputBeforePolling(t *testing.T) {
	called := false
	command := newWaitReadyCmd(func() (*status.Report, error) {
		called = true
		return nil, nil
	})
	command.SetArgs([]string{"--output=yaml"})

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "choose plain or json") {
		t.Fatalf("error = %v", err)
	}
	if called {
		t.Fatal("collector called for invalid output")
	}
}

func readyStatusReport() *status.Report {
	return &status.Report{
		SchemaVersion: "1.2",
		Healthy:       true,
		Health: status.HealthSummary{
			Overall: status.HealthHealthy,
		},
	}
}

func TestRunWaitReadyRejectsNegativeTimeout(t *testing.T) {
	command := newWaitReadyCmd(func() (*status.Report, error) {
		return readyStatusReport(), nil
	})
	command.SetArgs([]string{"--timeout=-1s"})

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "timeout must be zero or greater") {
		t.Fatalf("error = %v", err)
	}
}
