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

func TestValidateControlAPIOptions(t *testing.T) {
	base := apiCommandOptions{
		listen:        defaultAPIListenAddress,
		enableControl: true,
		controlToken:  "/etc/timesync-cli/api.token",
	}
	if err := validateControlAPIOptions(base, 0); err != nil {
		t.Fatalf("loopback control rejected: %v", err)
	}
	unix := base
	unix.unixSocket = "/run/timesync/api.sock"
	if err := validateControlAPIOptions(unix, 0); err != nil {
		t.Fatalf("Unix control rejected: %v", err)
	}

	missingToken := base
	missingToken.controlToken = ""
	if err := validateControlAPIOptions(missingToken, 0); err == nil {
		t.Fatal("missing control token accepted")
	}
	if err := validateControlAPIOptions(base, 1000); err == nil {
		t.Fatal("unprivileged control accepted")
	}
	remote := base
	remote.listen = "0.0.0.0:8080"
	remote.allowRemote = true
	if err := validateControlAPIOptions(remote, 0); err == nil {
		t.Fatal("remote plaintext control listener accepted")
	}
	disabled := apiCommandOptions{controlToken: "/etc/timesync-cli/api.token"}
	if err := validateControlAPIOptions(disabled, 1000); err == nil {
		t.Fatal("control token without enable flag accepted")
	}
}
