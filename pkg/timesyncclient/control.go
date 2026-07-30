package timesyncclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// WithControlToken returns a client copy authorized for opt-in control jobs.
// Plain HTTP is accepted for loopback and Unix-socket clients.
func (c *Client) WithControlToken(token string) (*Client, error) {
	token = strings.TrimSpace(token)
	if len(token) < 32 || len(token) > 512 {
		return nil, errors.New("control token length must be between 32 and 512 characters")
	}
	for _, char := range token {
		if char < 0x21 || char > 0x7e {
			return nil, errors.New("control token must contain printable ASCII characters without spaces")
		}
	}
	parsed, err := url.Parse(c.baseURL)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme == "http" && !clientHostIsLoopback(parsed.Hostname()) {
		return nil, errors.New("control authentication over TCP requires HTTPS or a loopback host")
	}
	clone := *c
	clone.controlToken = token
	return &clone, nil
}

// CreateControlJob persists a new job or returns the original idempotent job.
func (c *Client) CreateControlJob(ctx context.Context, idempotencyKey string, request ControlJobRequest) (ControlJob, bool, error) {
	var envelope struct {
		Job      ControlJob `json:"job"`
		Replayed bool       `json:"replayed"`
	}
	if c.controlToken == "" {
		return envelope.Job, false, errors.New("control token is required")
	}
	if !validClientIdempotencyKey(idempotencyKey) {
		return envelope.Job, false, errors.New("Idempotency-Key must contain 8 to 128 safe characters")
	}
	body, err := json.Marshal(request)
	if err != nil {
		return envelope.Job, false, fmt.Errorf("encode control job request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		c.baseURL+"/v1/control/jobs",
		bytes.NewReader(body),
	)
	if err != nil {
		return envelope.Job, false, err
	}
	httpRequest.Header.Set("Authorization", "Bearer "+c.controlToken)
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")
	httpRequest.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := c.httpClient.Do(httpRequest)
	if err != nil {
		return envelope.Job, false, fmt.Errorf("create time synchronization control job: %w", err)
	}
	defer response.Body.Close()
	responseBody, err := readLimited(response.Body)
	if err != nil {
		return envelope.Job, false, err
	}
	if response.StatusCode != http.StatusAccepted && response.StatusCode != http.StatusOK {
		return envelope.Job, false, decodeHTTPError(response.StatusCode, responseBody)
	}
	if err := json.Unmarshal(responseBody, &envelope); err != nil {
		return envelope.Job, false, fmt.Errorf("decode control job response: %w", err)
	}
	return envelope.Job, envelope.Replayed, nil
}

// ControlJob reads one durable job by ID.
func (c *Client) ControlJob(ctx context.Context, id string) (ControlJob, error) {
	var job ControlJob
	if c.controlToken == "" {
		return job, errors.New("control token is required")
	}
	if !validClientJobID(id) {
		return job, errors.New("control job ID has an invalid format")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/control/jobs/"+id, nil)
	if err != nil {
		return job, err
	}
	request.Header.Set("Authorization", "Bearer "+c.controlToken)
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return job, fmt.Errorf("read time synchronization control job: %w", err)
	}
	defer response.Body.Close()
	body, err := readLimited(response.Body)
	if err != nil {
		return job, err
	}
	if response.StatusCode != http.StatusOK {
		return job, decodeHTTPError(response.StatusCode, body)
	}
	if err := json.Unmarshal(body, &job); err != nil {
		return job, fmt.Errorf("decode control job: %w", err)
	}
	return job, nil
}

func clientHostIsLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validClientIdempotencyKey(value string) bool {
	if len(value) < 8 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z':
		case char >= 'A' && char <= 'Z':
		case char >= '0' && char <= '9':
		case char == '-', char == '_', char == '.', char == ':':
		default:
			return false
		}
	}
	return true
}

func validClientJobID(value string) bool {
	if len(value) < 8 || len(value) > 64 {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') &&
			(char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') &&
			char != '-' {
			return false
		}
	}
	return true
}
