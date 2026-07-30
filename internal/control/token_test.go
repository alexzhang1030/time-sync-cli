package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadTokenAcceptsPrivateRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	value := strings.Repeat("a", 64)
	if err := os.WriteFile(path, []byte(value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	token, err := LoadToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(token) != value {
		t.Fatalf("token = %q", token)
	}
}

func TestLoadTokenRejectsSharedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 64)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadToken(path); err == nil {
		t.Fatal("shared token file accepted")
	}
}

func TestLoadTokenRejectsSymlink(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "target")
	link := filepath.Join(directory, "token")
	if err := os.WriteFile(target, []byte(strings.Repeat("a", 64)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadToken(link); err == nil {
		t.Fatal("token symlink accepted")
	}
}
