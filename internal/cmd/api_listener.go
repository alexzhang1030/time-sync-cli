package cmd

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func openAPIListener(ctx context.Context, options apiCommandOptions) (net.Listener, string, func(), error) {
	if strings.TrimSpace(options.unixSocket) != "" {
		listener, cleanup, err := openUnixAPIListener(
			ctx,
			options.unixSocket,
			options.unixSocketMode,
			options.unixSocketGroup,
		)
		if err != nil {
			return nil, "", func() {}, err
		}
		return listener, "unix://" + options.unixSocket, cleanup, nil
	}

	if err := validateAPIListenAddress(options.listen, options.allowRemote); err != nil {
		return nil, "", func() {}, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", options.listen)
	if err != nil {
		return nil, "", func() {}, fmt.Errorf("listen for time synchronization API on %s: %w", options.listen, err)
	}
	return listener, "http://" + listener.Addr().String(), func() {}, nil
}

func openUnixAPIListener(ctx context.Context, path, rawMode, groupName string) (net.Listener, func(), error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if !filepath.IsAbs(path) || path == string(filepath.Separator) {
		return nil, func() {}, fmt.Errorf("Unix socket path must be an absolute file path")
	}
	mode, err := parseUnixSocketMode(rawMode)
	if err != nil {
		return nil, func() {}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, func() {}, fmt.Errorf("create Unix socket directory: %w", err)
	}
	if err := validateUnixSocketDirectory(filepath.Dir(path)); err != nil {
		return nil, func() {}, err
	}
	if err := removeStaleUnixSocket(path); err != nil {
		return nil, func() {}, err
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	if err != nil {
		return nil, func() {}, fmt.Errorf("listen for time synchronization API on %s: %w", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		_ = listener.Close()
		return nil, func() {}, fmt.Errorf("inspect Unix socket: %w", err)
	}
	closeWithCleanup := func() {
		_ = listener.Close()
		removeUnixSocketIfSame(path, info)
	}
	if err := os.Chmod(path, mode); err != nil {
		closeWithCleanup()
		return nil, func() {}, fmt.Errorf("set Unix socket mode: %w", err)
	}
	if strings.TrimSpace(groupName) != "" {
		group, err := user.LookupGroup(strings.TrimSpace(groupName))
		if err != nil {
			closeWithCleanup()
			return nil, func() {}, fmt.Errorf("resolve Unix socket group %q: %w", groupName, err)
		}
		gid, err := strconv.Atoi(group.Gid)
		if err != nil {
			closeWithCleanup()
			return nil, func() {}, fmt.Errorf("parse Unix socket group ID %q: %w", group.Gid, err)
		}
		if err := os.Chown(path, -1, gid); err != nil {
			closeWithCleanup()
			return nil, func() {}, fmt.Errorf("set Unix socket group %q: %w", groupName, err)
		}
	}

	cleanup := func() {
		removeUnixSocketIfSame(path, info)
	}
	return listener, cleanup, nil
}

func parseUnixSocketMode(raw string) (os.FileMode, error) {
	value := strings.TrimSpace(raw)
	value = strings.TrimPrefix(value, "0o")
	value = strings.TrimPrefix(value, "0O")
	if value == "" {
		return 0, fmt.Errorf("Unix socket mode is required")
	}
	parsed, err := strconv.ParseUint(value, 8, 32)
	if err != nil || parsed > 0o777 {
		return 0, fmt.Errorf("invalid Unix socket mode %q; use an octal permission such as 0660", raw)
	}
	return os.FileMode(parsed), nil
}

func removeStaleUnixSocket(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect Unix socket path: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("Unix socket path %s already exists as a non-socket file", path)
	}
	if !ownedByEffectiveUser(info) {
		return fmt.Errorf("Unix socket path %s must be owned by the API process user", path)
	}
	connection, dialErr := net.DialTimeout("unix", path, 100*time.Millisecond)
	if dialErr == nil {
		_ = connection.Close()
		return fmt.Errorf("Unix socket path %s is already serving connections", path)
	}
	current, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("reinspect stale Unix socket %s: %w", path, err)
	}
	if current.Mode()&os.ModeSocket == 0 || !os.SameFile(info, current) {
		return fmt.Errorf("Unix socket path %s changed during stale-socket inspection", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove stale Unix socket %s: %w", path, err)
	}
	return nil
}

func validateUnixSocketDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect Unix socket directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("Unix socket directory %s must be a directory", path)
	}
	if !ownedByEffectiveUser(info) {
		return fmt.Errorf("Unix socket directory %s must be owned by the API process user", path)
	}
	mode := info.Mode().Perm()
	if mode&0o022 != 0 || mode&0o300 != 0o300 {
		return fmt.Errorf("Unix socket directory %s requires owner write/execute access and protected group/world write access", path)
	}
	return nil
}

func ownedByEffectiveUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}

func removeUnixSocketIfSame(path string, expected os.FileInfo) {
	current, err := os.Lstat(path)
	if err == nil && os.SameFile(expected, current) {
		_ = os.Remove(path)
	}
}
