package timesyncclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
)

const maxJSONResponseBytes = 4 << 20

// Client calls the time-sync-cli v1 integration API.
type Client struct {
	baseURL      string
	httpClient   *http.Client
	controlToken string
}

// New creates a TCP HTTP client for a loopback or proxied API URL.
func New(baseURL string) (*Client, error) {
	return NewWithHTTPClient(baseURL, &http.Client{CheckRedirect: rejectRedirect})
}

// NewWithHTTPClient creates a client using a caller-provided HTTP stack.
func NewWithHTTPClient(baseURL string, httpClient *http.Client) (*Client, error) {
	if httpClient == nil {
		return nil, errors.New("HTTP client is required")
	}
	normalized, err := normalizeBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	return &Client{baseURL: normalized, httpClient: httpClient}, nil
}

// NewUnix creates a client for the packaged Unix socket.
func NewUnix(socketPath string) (*Client, error) {
	socketPath = filepath.Clean(strings.TrimSpace(socketPath))
	if !filepath.IsAbs(socketPath) || socketPath == string(filepath.Separator) {
		return nil, errors.New("Unix socket path must be an absolute file path")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
	}
	return &Client{
		baseURL:    "http://localhost",
		httpClient: &http.Client{Transport: transport, CheckRedirect: rejectRedirect},
	}, nil
}

// Status returns the cached role-aware status report.
func (c *Client) Status(ctx context.Context) (StatusReport, error) {
	var report StatusReport
	response, body, err := c.get(ctx, "/v1/status", "")
	if err != nil {
		return report, err
	}
	if response.StatusCode != http.StatusOK {
		return report, decodeHTTPError(response.StatusCode, body)
	}
	if err := json.Unmarshal(body, &report); err != nil {
		return report, fmt.Errorf("decode status response: %w", err)
	}
	return report, nil
}

// Readiness returns both ready and unready snapshots. Startup API errors are
// returned as HTTPError values.
func (c *Client) Readiness(ctx context.Context) (ReadinessSnapshot, error) {
	var snapshot ReadinessSnapshot
	response, body, err := c.get(ctx, "/v1/readiness", "")
	if err != nil {
		return snapshot, err
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusServiceUnavailable {
		return snapshot, decodeHTTPError(response.StatusCode, body)
	}
	if err := json.Unmarshal(body, &snapshot); err == nil && snapshot.SchemaVersion != "" {
		return snapshot, nil
	}
	return ReadinessSnapshot{}, decodeHTTPError(response.StatusCode, body)
}

// Events opens the SSE stream and resumes after lastEventID when it is set.
func (c *Client) Events(ctx context.Context, lastEventID string) (*EventStream, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/events", nil)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(lastEventID) != "" {
		request.Header.Set("Last-Event-ID", strings.TrimSpace(lastEventID))
	}
	request.Header.Set("Accept", "text/event-stream")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("open readiness event stream: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		defer response.Body.Close()
		body, readErr := readLimited(response.Body)
		if readErr != nil {
			return nil, readErr
		}
		return nil, decodeHTTPError(response.StatusCode, body)
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), maxJSONResponseBytes)
	return &EventStream{
		response: response,
		scanner:  scanner,
		lastID:   strings.TrimSpace(lastEventID),
	}, nil
}

func (c *Client) get(ctx context.Context, path, lastEventID string) (*http.Response, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, nil, err
	}
	if lastEventID != "" {
		request.Header.Set("Last-Event-ID", lastEventID)
	}
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, nil, fmt.Errorf("call time synchronization API: %w", err)
	}
	defer response.Body.Close()
	body, err := readLimited(response.Body)
	if err != nil {
		return response, nil, err
	}
	return response, body, nil
}

func normalizeBaseURL(value string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return "", fmt.Errorf("parse API base URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("API base URL scheme must be http or https")
	}
	if parsed.Host == "" {
		return "", errors.New("API base URL host is required")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("API base URL accepts a host and optional path prefix")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func rejectRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func readLimited(reader io.Reader) ([]byte, error) {
	limited := io.LimitReader(reader, maxJSONResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read time synchronization API response: %w", err)
	}
	if len(body) > maxJSONResponseBytes {
		return nil, errors.New("time synchronization API response exceeds 4 MiB")
	}
	return body, nil
}

func decodeHTTPError(statusCode int, body []byte) error {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &envelope)
	return &HTTPError{
		StatusCode: statusCode,
		Code:       envelope.Error.Code,
		Message:    envelope.Error.Message,
	}
}

// EventStream reads one SSE connection.
type EventStream struct {
	response *http.Response
	scanner  *bufio.Scanner
	lastID   string
}

// Next blocks until the next JSON readiness event is available.
func (s *EventStream) Next() (Event, error) {
	var data bytes.Buffer
	eventName := ""
	eventID := ""
	for s.scanner.Scan() {
		line := s.scanner.Text()
		if line == "" {
			if data.Len() == 0 {
				continue
			}
			return s.decodeEvent(eventName, eventID, data.Bytes())
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			eventID = value
		case "event":
			eventName = value
		case "data":
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(value)
		}
	}
	if err := s.scanner.Err(); err != nil {
		return Event{}, fmt.Errorf("read readiness event stream: %w", err)
	}
	if data.Len() > 0 {
		return s.decodeEvent(eventName, eventID, data.Bytes())
	}
	return Event{}, io.EOF
}

// LastEventID returns the latest server cursor received by this stream.
func (s *EventStream) LastEventID() string {
	return s.lastID
}

// Close releases the SSE response body.
func (s *EventStream) Close() error {
	return s.response.Body.Close()
}

func (s *EventStream) decodeEvent(eventName, eventID string, data []byte) (Event, error) {
	var event Event
	if err := json.Unmarshal(data, &event); err != nil {
		return event, fmt.Errorf("decode readiness event: %w", err)
	}
	if event.Type == "" {
		event.Type = eventName
	}
	if eventName != "" && event.Type != eventName {
		return Event{}, fmt.Errorf("SSE event name %q differs from payload type %q", eventName, event.Type)
	}
	if eventID != "" {
		s.lastID = eventID
	}
	return event, nil
}
