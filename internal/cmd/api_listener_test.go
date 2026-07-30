package cmd

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestOpenUnixAPIListenerCreatesSocketWithMode(t *testing.T) {
	path := filepath.Join(shortSocketTempDir(t), "runtime", "api.sock")
	listener, cleanup, err := openUnixAPIListener(context.Background(), path, "0600", "")
	skipRestrictedUnixSocket(t, err)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	defer cleanup()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v", info.Mode())
	}
	connection, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	_ = connection.Close()
}

func TestOpenUnixAPIListenerProtectsExistingFile(t *testing.T) {
	path := filepath.Join(shortSocketTempDir(t), "api.sock")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openUnixAPIListener(context.Background(), path, "0600", ""); err == nil {
		t.Fatal("existing regular file accepted")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "keep" {
		t.Fatalf("existing file changed: data=%q err=%v", data, err)
	}
}

func TestOpenUnixAPIListenerRejectsSharedDirectory(t *testing.T) {
	directory := filepath.Join(shortSocketTempDir(t), "shared")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, 0o777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "api.sock")
	if _, _, err := openUnixAPIListener(context.Background(), path, "0600", ""); err == nil {
		t.Fatal("shared Unix socket directory accepted")
	}
}

func TestOpenUnixAPIListenerRejectsSymlinkDirectory(t *testing.T) {
	root := shortSocketTempDir(t)
	directory := filepath.Join(root, "runtime")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "runtime-link")
	if err := os.Symlink(directory, link); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(link, "api.sock")
	if _, _, err := openUnixAPIListener(context.Background(), path, "0600", ""); err == nil {
		t.Fatal("symlink Unix socket directory accepted")
	}
}

func TestParseUnixSocketMode(t *testing.T) {
	for _, input := range []string{"0660", "660", "0o660"} {
		mode, err := parseUnixSocketMode(input)
		if err != nil || mode.Perm() != 0o660 {
			t.Fatalf("mode %q = %v, %v", input, mode, err)
		}
	}
	for _, input := range []string{"", "888", "1000", "u+rw"} {
		if _, err := parseUnixSocketMode(input); err == nil {
			t.Errorf("mode %q accepted", input)
		}
	}
}

func TestOpenAPIListenerUsesUnixSocketWhenConfigured(t *testing.T) {
	path := filepath.Join(shortSocketTempDir(t), "api.sock")
	listener, endpoint, cleanup, err := openAPIListener(context.Background(), apiCommandOptions{
		unixSocket:     path,
		unixSocketMode: "0600",
	})
	skipRestrictedUnixSocket(t, err)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	defer cleanup()
	if !strings.HasPrefix(endpoint, "unix://") {
		t.Fatalf("endpoint = %q", endpoint)
	}
}

func shortSocketTempDir(t *testing.T) string {
	t.Helper()
	path, err := os.MkdirTemp("/tmp", "tsa-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(path)
	})
	return path
}

func skipRestrictedUnixSocket(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, syscall.EPERM) {
		t.Skip("sandbox blocks Unix socket binding")
	}
}
