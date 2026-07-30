package control

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"unicode"

	"github.com/alexzhang1030/time-sync-cli/internal/model"
)

const (
	minIdempotencyKeyLength = 8
	maxIdempotencyKeyLength = 128
)

func ValidateRequest(request Request) error {
	switch request.Operation {
	case OperationApply:
		if request.Apply == nil {
			return errors.New("apply parameters are required for an apply job")
		}
		if err := validateApplyParameters(*request.Apply); err != nil {
			return err
		}
	case OperationRollback:
		if request.Apply != nil {
			return errors.New("apply parameters are accepted only for an apply job")
		}
	default:
		return fmt.Errorf("operation must be %q or %q", OperationApply, OperationRollback)
	}
	if !request.EffectiveDryRun() && !request.Confirm {
		return errors.New("confirm=true is required when dry_run=false")
	}
	return nil
}

func ValidateIdempotencyKey(value string) error {
	if len(value) < minIdempotencyKeyLength || len(value) > maxIdempotencyKeyLength {
		return fmt.Errorf("Idempotency-Key length must be between %d and %d characters", minIdempotencyKeyLength, maxIdempotencyKeyLength)
	}
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z':
		case char >= 'A' && char <= 'Z':
		case char >= '0' && char <= '9':
		case char == '-', char == '_', char == '.', char == ':':
		default:
			return errors.New("Idempotency-Key contains an unsupported character")
		}
	}
	return nil
}

func validateApplyParameters(parameters ApplyParameters) error {
	switch parameters.Role {
	case model.RoleAuto:
	case model.RoleMaster:
	case model.RoleClient:
	default:
		return errors.New("apply.role must be auto, master, or client")
	}
	if parameters.Iface != "" && !validInterfaceName(parameters.Iface) {
		return errors.New("apply.iface must be a Linux interface name with at most 15 safe characters")
	}
	if parameters.Role != model.RoleAuto && parameters.Iface == "" {
		return fmt.Errorf("apply.iface is required for role %s", parameters.Role)
	}
	if parameters.Role == model.RoleClient {
		if !validHost(parameters.Source) {
			return errors.New("apply.source must be an IP address or DNS hostname")
		}
	} else if parameters.Source != "" {
		return errors.New("apply.source is accepted only for the client role")
	}
	if parameters.NTPPool != "" && !validHost(parameters.NTPPool) {
		return errors.New("apply.ntp_pool must be an IP address or DNS hostname")
	}
	if parameters.NTPServeCIDR != "" {
		if parameters.Role != model.RoleMaster {
			return errors.New("apply.ntp_serve_cidr is accepted only for the master role")
		}
		if _, _, err := net.ParseCIDR(parameters.NTPServeCIDR); err != nil {
			return errors.New("apply.ntp_serve_cidr must be a valid CIDR")
		}
	}
	return nil
}

func validInterfaceName(value string) bool {
	if len(value) == 0 || len(value) > 15 {
		return false
	}
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z':
		case char >= 'A' && char <= 'Z':
		case char >= '0' && char <= '9':
		case char == '_', char == '.', char == '-':
		default:
			return false
		}
	}
	return true
}

func validHost(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 253 || containsControlOrSpace(value) {
		return false
	}
	if net.ParseIP(value) != nil {
		return true
	}
	labels := strings.Split(value, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if (char < 'a' || char > 'z') &&
				(char < 'A' || char > 'Z') &&
				(char < '0' || char > '9') &&
				char != '-' {
				return false
			}
		}
	}
	return true
}

func containsControlOrSpace(value string) bool {
	for _, char := range value {
		if unicode.IsControl(char) || unicode.IsSpace(char) {
			return true
		}
	}
	return false
}
