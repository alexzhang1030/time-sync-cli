package packaging

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestObserverServiceUsesInstalledBinaryAndUnixSocket(t *testing.T) {
	root := packageRoot(t)
	unit := readFile(t, filepath.Join(root, "packaging", "systemd", "timesync-api.service"))
	for _, required := range []string{
		"ExecStart=/usr/bin/timesync api --unix-socket /run/timesync/api.sock",
		"--unix-socket-group timesync-api",
		"ProtectSystem=strict",
		"ProtectClock=yes",
		"NoNewPrivileges=yes",
		"RestrictAddressFamilies=AF_UNIX",
	} {
		if !strings.Contains(unit, required) {
			t.Errorf("service is missing %q", required)
		}
	}
}

func TestPackageIncludesObserverAssets(t *testing.T) {
	root := packageRoot(t)
	config := readFile(t, filepath.Join(root, "packaging", "nfpm.yaml.tpl"))
	for _, required := range []string{
		"/usr/bin/timesync",
		"/usr/lib/systemd/system/timesync-api.service",
		"/usr/lib/sysusers.d/time-sync-cli.conf",
		"postinstall: packaging/scripts/postinstall.sh",
		"postremove: packaging/scripts/postremove.sh",
	} {
		if !strings.Contains(config, required) {
			t.Errorf("package template is missing %q", required)
		}
	}
	sysusers := strings.TrimSpace(readFile(t, filepath.Join(root, "packaging", "sysusers", "time-sync-cli.conf")))
	if sysusers != "g timesync-api - -" {
		t.Fatalf("sysusers entry = %q", sysusers)
	}
}

func packageRoot(t *testing.T) string {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve packaging test source")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(source), ".."))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
