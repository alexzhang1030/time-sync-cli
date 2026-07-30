package control

import (
	"context"
	"time"

	"github.com/alexzhang1030/time-sync-cli/internal/model"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

const SchemaVersion = "1.0"

// Operation identifies one privileged control action.
type Operation string

const (
	OperationApply    Operation = "apply"
	OperationRollback Operation = "rollback"
)

// JobStatus identifies the durable lifecycle of a control job.
type JobStatus string

const (
	JobQueued    JobStatus = "queued"
	JobRunning   JobStatus = "running"
	JobSucceeded JobStatus = "succeeded"
	JobFailed    JobStatus = "failed"
)

// ApplyParameters maps the HTTP contract to the existing role planner.
type ApplyParameters struct {
	Role         model.Role `json:"role"`
	Iface        string     `json:"iface,omitempty"`
	NTPPool      string     `json:"ntp_pool,omitempty"`
	NTPServeCIDR string     `json:"ntp_serve_cidr,omitempty"`
	Source       string     `json:"source,omitempty"`
	PTP          bool       `json:"ptp"`
}

// Request creates one dry-run or confirmed control job.
type Request struct {
	Operation Operation        `json:"operation"`
	DryRun    *bool            `json:"dry_run,omitempty"`
	Confirm   bool             `json:"confirm"`
	Apply     *ApplyParameters `json:"apply,omitempty"`
}

// EffectiveDryRun applies the safe default for omitted JSON fields.
func (r Request) EffectiveDryRun() bool {
	return r.DryRun == nil || *r.DryRun
}

// RollbackPlan describes state restored by a rollback dry-run.
type RollbackPlan struct {
	Role          model.Role `json:"role"`
	AppliedAt     string     `json:"applied_at"`
	RestorePaths  []string   `json:"restore_paths,omitempty"`
	RemovePaths   []string   `json:"remove_paths,omitempty"`
	ReenableUnits []string   `json:"reenable_units,omitempty"`
}

// Result captures plans, conflicts, and post-execution validation.
type Result struct {
	Plan         *model.Plan    `json:"plan,omitempty"`
	RollbackPlan *RollbackPlan  `json:"rollback_plan,omitempty"`
	Conflicts    []string       `json:"conflicts,omitempty"`
	Validation   *status.Report `json:"validation,omitempty"`
}

// Job is the public durable control job representation.
type Job struct {
	SchemaVersion string           `json:"schema_version"`
	ID            string           `json:"id"`
	Operation     Operation        `json:"operation"`
	Status        JobStatus        `json:"status"`
	DryRun        bool             `json:"dry_run"`
	Confirmed     bool             `json:"confirmed"`
	Apply         *ApplyParameters `json:"apply,omitempty"`
	RequestedAt   time.Time        `json:"requested_at"`
	StartedAt     *time.Time       `json:"started_at,omitempty"`
	CompletedAt   *time.Time       `json:"completed_at,omitempty"`
	Result        *Result          `json:"result,omitempty"`
	Error         string           `json:"error,omitempty"`
}

// Runner executes a validated request. Service serializes every call.
type Runner interface {
	Run(context.Context, Request) (Result, error)
}
