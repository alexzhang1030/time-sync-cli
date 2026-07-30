// Package timesyncclient provides a small client for the time-sync-cli v1
// integration API over loopback TCP or a Unix socket.
package timesyncclient

import (
	"encoding/json"
	"fmt"
	"time"
)

// HealthState is the stable overall or component health value.
type HealthState string

const (
	HealthHealthy       HealthState = "healthy"
	HealthDegraded      HealthState = "degraded"
	HealthUnhealthy     HealthState = "unhealthy"
	HealthUnknown       HealthState = "unknown"
	HealthDisabled      HealthState = "disabled"
	HealthInactive      HealthState = "inactive"
	HealthNotApplicable HealthState = "not_applicable"
	HealthUnmanaged     HealthState = "unmanaged"
)

// HealthSummary contains role-aware time synchronization health.
type HealthSummary struct {
	Overall     HealthState `json:"overall"`
	NTP         HealthState `json:"ntp"`
	PTPLink     HealthState `json:"ptp_link"`
	PTPAccuracy HealthState `json:"ptp_accuracy"`
	Clock       HealthState `json:"clock"`
	Discipline  HealthState `json:"discipline"`
	Guard       HealthState `json:"guard"`
}

// StatusReport captures stable top-level status fields. Subsystem payloads stay
// available as raw JSON so additive server fields remain forward compatible.
type StatusReport struct {
	SchemaVersion     string          `json:"schema_version"`
	Health            HealthSummary   `json:"health"`
	Chrony            json.RawMessage `json:"chrony"`
	PTP               json.RawMessage `json:"ptp"`
	Clock             json.RawMessage `json:"clock"`
	Systemd           json.RawMessage `json:"systemd"`
	Role              string          `json:"role"`
	ConfiguredRole    string          `json:"configured_role"`
	ConfiguredPTP     bool            `json:"configured_ptp"`
	ManagementState   string          `json:"management_state"`
	ManagementDetail  string          `json:"management_detail,omitempty"`
	Source            string          `json:"source"`
	Offset            string          `json:"offset"`
	Healthy           bool            `json:"healthy"`
	NTPHealth         bool            `json:"ntp_health"`
	PTPHealth         string          `json:"ptp_health"`
	ClockHealth       string          `json:"clock_health"`
	SystemClockSource string          `json:"system_clock_source"`
	ClockFlow         string          `json:"clock_flow"`
	Warnings          []string        `json:"warnings,omitempty"`
}

// ReadinessSnapshot is the stable deployment and supervision gate.
type ReadinessSnapshot struct {
	SchemaVersion string        `json:"schema_version"`
	ObservedAt    time.Time     `json:"observed_at"`
	Ready         bool          `json:"ready"`
	Health        HealthState   `json:"health"`
	StableFor     string        `json:"stable_for"`
	Status        *StatusReport `json:"status,omitempty"`
	Error         string        `json:"error,omitempty"`
}

// Event is one SSE readiness snapshot or transition.
type Event struct {
	Type           string      `json:"type"`
	BootID         string      `json:"boot_id"`
	PreviousHealth HealthState `json:"previous_health"`
	Reason         string      `json:"reason"`
	ReadinessSnapshot
}

// HTTPError records a non-success response from the integration API.
type HTTPError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *HTTPError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("time synchronization API returned HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("time synchronization API returned HTTP %d (%s): %s", e.StatusCode, e.Code, e.Message)
}
