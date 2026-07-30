package control

import (
	"context"
	"fmt"
	"sort"

	"github.com/alexzhang1030/time-sync-cli/internal/apply"
	"github.com/alexzhang1030/time-sync-cli/internal/model"
	"github.com/alexzhang1030/time-sync-cli/internal/planner"
	"github.com/alexzhang1030/time-sync-cli/internal/status"
)

// SystemRunner executes jobs through the existing planner, applier, rollback,
// and role-aware status collector.
type SystemRunner struct{}

func (SystemRunner) Run(ctx context.Context, request Request) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if request.EffectiveDryRun() {
		return runRequest(ctx, request)
	}
	var result Result
	err := apply.WithMutationLock(func() error {
		var runErr error
		result, runErr = runRequest(ctx, request)
		return runErr
	})
	return result, err
}

func runRequest(ctx context.Context, request Request) (Result, error) {
	switch request.Operation {
	case OperationApply:
		return runApply(ctx, request)
	case OperationRollback:
		return runRollback(ctx, request)
	default:
		return Result{}, fmt.Errorf("unsupported control operation %q", request.Operation)
	}
}

func runApply(ctx context.Context, request Request) (Result, error) {
	parameters := *request.Apply
	options := model.ApplyOptions{
		Role:         parameters.Role,
		Iface:        parameters.Iface,
		NTPPool:      parameters.NTPPool,
		NTPServeCIDR: parameters.NTPServeCIDR,
		Source:       parameters.Source,
		PTP:          parameters.PTP,
		DryRun:       request.EffectiveDryRun(),
		Yes:          request.Confirm,
	}
	plan, err := planner.Plan(options)
	if err != nil {
		return Result{}, err
	}
	result := Result{Plan: plan}
	if request.EffectiveDryRun() {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	conflicts, err := apply.UnmanagedConflicts(plan)
	if err != nil {
		return result, err
	}
	result.Conflicts = conflicts
	if err := apply.ValidatePTPHardware(options); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := apply.DefaultApplier().Apply(plan); err != nil {
		return result, err
	}
	validation, err := status.Collect()
	result.Validation = validation
	if err != nil {
		return result, fmt.Errorf("collect status after apply: %w", err)
	}
	return result, nil
}

func runRollback(ctx context.Context, request Request) (Result, error) {
	rollbackPlan, err := planRollback()
	if err != nil {
		return Result{}, err
	}
	result := Result{RollbackPlan: rollbackPlan}
	if request.EffectiveDryRun() {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := apply.DefaultApplier().Rollback(); err != nil {
		return result, err
	}
	validation, err := status.Collect()
	result.Validation = validation
	if err != nil {
		return result, fmt.Errorf("collect status after rollback: %w", err)
	}
	return result, nil
}

func planRollback() (*RollbackPlan, error) {
	state, err := apply.LoadState("")
	if err != nil {
		return nil, fmt.Errorf("load rollback state: %w", err)
	}
	restorePaths := make([]string, 0, len(state.Backups))
	for path := range state.Backups {
		restorePaths = append(restorePaths, path)
	}
	sort.Strings(restorePaths)
	removePaths := append([]string(nil), state.Created...)
	sort.Strings(removePaths)
	reenableUnits := append([]string(nil), state.Disabled...)
	sort.Strings(reenableUnits)
	return &RollbackPlan{
		Role:          state.Role,
		AppliedAt:     state.AppliedAt,
		RestorePaths:  restorePaths,
		RemovePaths:   removePaths,
		ReenableUnits: reenableUnits,
	}, nil
}
