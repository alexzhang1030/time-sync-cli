package timesyncclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestClientReadsStatusAndUnreadySnapshot(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1/status":
			return testResponse(http.StatusOK, `{"schema_version":"1.2","health":{"overall":"healthy"},"chrony":{},"ptp":{},"clock":{},"systemd":{},"healthy":true}`), nil
		case "/v1/readiness":
			return testResponse(http.StatusServiceUnavailable, `{"schema_version":"1.1","observed_at":"2023-11-14T22:13:20Z","ready":false,"health":"degraded","stable_for":"5s"}`), nil
		default:
			return testResponse(http.StatusNotFound, ""), nil
		}
	})}

	client, err := NewWithHTTPClient("http://localhost", httpClient)
	if err != nil {
		t.Fatal(err)
	}
	report, err := client.Status(context.Background())
	if err != nil || report.SchemaVersion != "1.2" || report.Health.Overall != HealthHealthy {
		t.Fatalf("status = %+v, err = %v", report, err)
	}
	snapshot, err := client.Readiness(context.Background())
	if err != nil || snapshot.Ready || snapshot.Health != HealthDegraded {
		t.Fatalf("readiness = %+v, err = %v", snapshot, err)
	}
}

func TestClientDecodesAPIError(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return testResponse(http.StatusServiceUnavailable, `{"error":{"code":"STATUS_UNAVAILABLE","message":"status unavailable"}}`), nil
	})}
	client, err := NewWithHTTPClient("http://localhost", httpClient)
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.Status(context.Background())
	var apiErr *HTTPError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable || apiErr.Code != "STATUS_UNAVAILABLE" {
		t.Fatalf("error = %#v", err)
	}
}

func TestEventStreamSendsAndAdvancesCursor(t *testing.T) {
	var receivedCursor string
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		receivedCursor = r.Header.Get("Last-Event-ID")
		body := strings.Join([]string{
			"id: test-boot:2",
			"event: ready",
			"data: {\"type\":\"ready\",\"boot_id\":\"test-boot\",\"previous_health\":\"healthy\",\"reason\":\"stable_window_satisfied\",\"schema_version\":\"1.1\",\"observed_at\":\"2023-11-14T22:13:20Z\",\"ready\":true,\"health\":\"healthy\",\"stable_for\":\"5s\"}",
			"",
			"",
		}, "\n")
		response := testResponse(http.StatusOK, body)
		response.Header.Set("Content-Type", "text/event-stream")
		return response, nil
	})}
	client, err := NewWithHTTPClient("http://localhost", httpClient)
	if err != nil {
		t.Fatal(err)
	}

	stream, err := client.Events(context.Background(), "test-boot:1")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	event, err := stream.Next()
	if err != nil {
		t.Fatal(err)
	}
	if receivedCursor != "test-boot:1" || stream.LastEventID() != "test-boot:2" {
		t.Fatalf("received cursor = %q, stream cursor = %q", receivedCursor, stream.LastEventID())
	}
	if event.Type != "ready" || !event.Ready || event.BootID != "test-boot" {
		t.Fatalf("event = %+v", event)
	}
}

func TestNewValidatesBaseURL(t *testing.T) {
	for _, value := range []string{"", "unix:///run/timesync/api.sock", "http:///missing-host", "http://user:pass@localhost"} {
		if _, err := New(value); err == nil {
			t.Errorf("base URL %q accepted", value)
		}
	}
}

func TestDefaultClientDoesNotFollowRedirects(t *testing.T) {
	client, err := New("http://localhost")
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodGet, "http://localhost/redirected", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.httpClient.CheckRedirect(request, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("redirect policy error = %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func testResponse(statusCode int, body string) *http.Response {
	return &http.Response{
		StatusCode: statusCode,
		Status:     fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode)),
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}
