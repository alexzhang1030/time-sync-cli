package control

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	minTokenLength = 32
	maxTokenLength = 512
)

// LoadToken reads an owner-only bearer token without following a substituted
// file after inspection.
func LoadToken(path string) ([]byte, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if !filepath.IsAbs(path) || path == string(filepath.Separator) {
		return nil, errors.New("control token path must be an absolute file path")
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect control token file: %w", err)
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("control token must be an owner-only regular file")
	}
	if stat, ok := before.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Geteuid() {
		return nil, errors.New("control token owner must match the API process user")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open control token file: %w", err)
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect opened control token file: %w", err)
	}
	if !os.SameFile(before, after) {
		return nil, errors.New("control token file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxTokenLength+2))
	if err != nil {
		return nil, fmt.Errorf("read control token file: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if len(token) < minTokenLength || len(token) > maxTokenLength {
		return nil, fmt.Errorf("control token length must be between %d and %d characters", minTokenLength, maxTokenLength)
	}
	for _, char := range token {
		if char < 0x21 || char > 0x7e {
			return nil, errors.New("control token must contain printable ASCII characters without spaces")
		}
	}
	return []byte(token), nil
}
