package cmd

import (
	"strings"
	"testing"
)

func TestValidateAPIListenAddress(t *testing.T) {
	for _, address := range []string{
		"127.0.0.1:8080",
		"[::1]:8080",
		"localhost:8080",
	} {
		t.Run(address, func(t *testing.T) {
			if err := validateAPIListenAddress(address, false); err != nil {
				t.Fatalf("loopback address rejected: %v", err)
			}
		})
	}
}

func TestValidateAPIListenAddressRequiresExplicitRemoteAccess(t *testing.T) {
	for _, address := range []string{
		"0.0.0.0:8080",
		"[::]:8080",
		"192.168.1.20:8080",
		"timesync-host:8080",
	} {
		t.Run(address, func(t *testing.T) {
			err := validateAPIListenAddress(address, false)
			if err == nil || !strings.Contains(err.Error(), "--allow-remote") {
				t.Fatalf("error = %v", err)
			}
			if err := validateAPIListenAddress(address, true); err != nil {
				t.Fatalf("explicit remote address rejected: %v", err)
			}
		})
	}
}

func TestValidateAPIListenAddressRejectsMalformedInput(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "127.0.0.1:", "http://127.0.0.1:8080"} {
		t.Run(address, func(t *testing.T) {
			if err := validateAPIListenAddress(address, false); err == nil {
				t.Fatal("malformed address accepted")
			}
		})
	}
}
