package timesyncclient

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

const clientTestControlToken = "0123456789abcdef0123456789abcdef"

func TestControlClientCreatesJobWithAuthenticationAndIdempotency(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.Header.Get("Authorization") != "Bearer "+clientTestControlToken {
			t.Fatalf("authorization header = %q", request.Header.Get("Authorization"))
		}
		if request.Header.Get("Idempotency-Key") != "deploy-host-0001" {
			t.Fatalf("idempotency key = %q", request.Header.Get("Idempotency-Key"))
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `"operation":"apply"`) {
			t.Fatalf("request body = %s", body)
		}
		return testResponse(http.StatusAccepted, `{"job":{"schema_version":"1.0","id":"job-test-0001","operation":"apply","status":"queued","dry_run":true,"confirmed":false,"requested_at":"2023-11-14T22:13:20Z"},"replayed":false}`), nil
	})}
	client, err := NewWithHTTPClient("http://127.0.0.1:8080", httpClient)
	if err != nil {
		t.Fatal(err)
	}
	client, err = client.WithControlToken(clientTestControlToken)
	if err != nil {
		t.Fatal(err)
	}

	job, replayed, err := client.CreateControlJob(context.Background(), "deploy-host-0001", ControlJobRequest{
		Operation: ControlApply,
		Apply:     &ApplyParameters{Role: "auto"},
	})
	if err != nil || replayed || job.ID != "job-test-0001" || !job.DryRun {
		t.Fatalf("job=%+v replayed=%v err=%v", job, replayed, err)
	}
}

func TestControlClientReadsJob(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/v1/control/jobs/job-test-0001" {
			t.Fatalf("path = %q", request.URL.Path)
		}
		return testResponse(http.StatusOK, `{"schema_version":"1.0","id":"job-test-0001","operation":"rollback","status":"succeeded","dry_run":true,"confirmed":false,"requested_at":"2023-11-14T22:13:20Z"}`), nil
	})}
	client, err := NewWithHTTPClient("https://timesync.example.com", httpClient)
	if err != nil {
		t.Fatal(err)
	}
	client, err = client.WithControlToken(clientTestControlToken)
	if err != nil {
		t.Fatal(err)
	}
	job, err := client.ControlJob(context.Background(), "job-test-0001")
	if err != nil || job.Status != "succeeded" {
		t.Fatalf("job=%+v err=%v", job, err)
	}
}

func TestControlClientRequiresSecureRemoteTransport(t *testing.T) {
	client, err := New("http://timesync.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.WithControlToken(clientTestControlToken); err == nil {
		t.Fatal("plaintext remote control token accepted")
	}
}
