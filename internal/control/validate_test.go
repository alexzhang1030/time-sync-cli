package control

import (
	"context"
	"strings"
	"testing"

	"github.com/alexzhang1030/time-sync-cli/internal/model"
)

func TestValidateRequestDefaultsToDryRun(t *testing.T) {
	request := Request{
		Operation: OperationApply,
		Apply: &ApplyParameters{
			Role:   model.RoleClient,
			Iface:  "eth0",
			Source: "master-host",
			PTP:    true,
		},
	}
	if err := ValidateRequest(request); err != nil {
		t.Fatal(err)
	}
	if !request.EffectiveDryRun() {
		t.Fatal("omitted dry_run did not default to true")
	}
}

func TestValidateRequestRequiresExecutionConfirmation(t *testing.T) {
	dryRun := false
	request := Request{
		Operation: OperationRollback,
		DryRun:    &dryRun,
	}
	if err := ValidateRequest(request); err == nil || !strings.Contains(err.Error(), "confirm=true") {
		t.Fatalf("error = %v", err)
	}
	request.Confirm = true
	if err := ValidateRequest(request); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRequestRejectsConfigurationInjection(t *testing.T) {
	for _, parameters := range []ApplyParameters{
		{Role: model.RoleClient, Iface: "eth0\nExecStart=/bin/sh", Source: "master-host"},
		{Role: model.RoleClient, Iface: "eth0", Source: "host\nallow all"},
		{Role: model.RoleAuto, NTPPool: "pool.ntp.org iburst"},
		{Role: model.RoleMaster, Iface: "eth0", NTPServeCIDR: "all"},
	} {
		request := Request{Operation: OperationApply, Apply: &parameters}
		if err := ValidateRequest(request); err == nil {
			t.Errorf("parameters accepted: %+v", parameters)
		}
	}
}

func TestValidateIdempotencyKey(t *testing.T) {
	for _, value := range []string{"deploy-2026:host-01", "01234567"} {
		if err := ValidateIdempotencyKey(value); err != nil {
			t.Errorf("key %q: %v", value, err)
		}
	}
	for _, value := range []string{"short", "contains space", strings.Repeat("a", 129)} {
		if err := ValidateIdempotencyKey(value); err == nil {
			t.Errorf("key %q accepted", value)
		}
	}
}

func TestSystemRunnerApplyDryRun(t *testing.T) {
	result, err := (SystemRunner{}).Run(context.Background(), Request{
		Operation: OperationApply,
		Apply: &ApplyParameters{
			Role:    model.RoleAuto,
			NTPPool: "pool.ntp.org",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Plan == nil || result.Plan.Role != model.RoleAuto {
		t.Fatalf("result = %+v", result)
	}
}
