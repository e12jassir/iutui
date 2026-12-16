package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const maxUnixSocketPathLen = 104

// checkDirOwnerUID verifies that info is owned by the current user on Unix
// platforms (overridden in paths_unix.go).
var checkDirOwnerUID = func(os.FileInfo) bool { return true }

// Paths holds resolved XDG base directories and runtime socket path for iutui.
type Paths struct {
	ConfigDir  string
	CacheDir   string
	StateDir   string
	RuntimeDir string
	SocketPath string
}

// ResolvePaths resolves XDG Base Directory paths for iutui, falling back to
// standard user directories when XDG environment variables are unset.
func ResolvePaths() Paths {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}

	configDir := resolveXDGDir("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	cacheDir := resolveXDGDir("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	stateDir := resolveXDGDir("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))

	var runtimeDir, socketPath string
	if xdgRuntime := os.Getenv("XDG_RUNTIME_DIR"); xdgRuntime != "" {
		candDir := filepath.Join(xdgRuntime, "iutui")
		candSock := filepath.Join(candDir, "mpv.sock")
		if len(candSock) <= maxUnixSocketPathLen {
			runtimeDir = candDir
			socketPath = candSock
		} else {
			runtimeDir = ensureSafeRuntimeDir(fmt.Sprintf("/tmp/iutui-%d", os.Getuid()))
			socketPath = filepath.Join(runtimeDir, "m.sock")
		}
	} else {
		runtimeDir = ensureSafeRuntimeDir(fmt.Sprintf("/tmp/iutui-%d", os.Getuid()))
		socketPath = filepath.Join(runtimeDir, "mpv.sock")
		if len(socketPath) > maxUnixSocketPathLen {
			socketPath = filepath.Join(runtimeDir, "m.sock")
		}
	}

	return Paths{
		ConfigDir:  configDir,
		CacheDir:   cacheDir,
		StateDir:   stateDir,
		RuntimeDir: runtimeDir,
		SocketPath: socketPath,
	}
}

// ensureSafeRuntimeDir verifies with Lstat that candidate is either absent or a
// non-symlink directory owned by the current UID with 0700 permissions. If an
// unsafe pre-existing entry is detected, it allocates a private 0700 directory
// via os.MkdirTemp instead.
func ensureSafeRuntimeDir(candidate string) string {
	info, err := os.Lstat(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return candidate
		}
		return makePrivateFallbackDir(candidate)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || !checkDirOwnerUID(info) || info.Mode().Perm() != 0o700 {
		return makePrivateFallbackDir(candidate)
	}
	return candidate
}

func makePrivateFallbackDir(fallback string) string {
	dir, err := os.MkdirTemp("", fmt.Sprintf("iutui-%d-*", os.Getuid()))
	if err != nil {
		return fallback
	}
	return dir
}

func resolveXDGDir(envVar, fallbackBase string) string {
	if base := os.Getenv(envVar); base != "" {
		return filepath.Join(base, "iutui")
	}
	return filepath.Join(fallbackBase, "iutui")
}
