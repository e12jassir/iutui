package platform

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const migratedMarker = ".migrated"

type migrationPair struct {
	src string
	dst string
}

// MigrateFromYT performs a one-time copy of user data from prior ytx or legacy
// yt/yt_terminal directories into the resolved iutui XDG directories. Legacy
// files are never moved or deleted, existing destination files are never
// overwritten, and any file or directory matching *cookie* is skipped. When ytx
// directories exist, they take precedence over older yt ones for conflicting
// files while yt-only files are still migrated. It returns true if at least one
// directory was migrated.
func MigrateFromYT(p Paths) (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}

	pairs := []migrationPair{
		{src: filepath.Join(home, ".local", "state", "ytx"), dst: p.StateDir},
		{src: filepath.Join(home, ".cache", "ytx"), dst: p.CacheDir},
		{src: filepath.Join(home, ".config", "ytx"), dst: p.ConfigDir},
		{src: filepath.Join(home, ".local", "state", "yt"), dst: p.StateDir},
		{src: filepath.Join(home, ".cache", "yt_terminal"), dst: p.CacheDir},
		{src: filepath.Join(home, ".config", "yt"), dst: p.ConfigDir},
	}

	alreadyMigrated := make(map[string]bool, 3)
	for _, pair := range pairs {
		if pair.dst == "" {
			alreadyMigrated[pair.dst] = true
			continue
		}
		if _, checked := alreadyMigrated[pair.dst]; checked {
			continue
		}
		markerPath := filepath.Join(pair.dst, migratedMarker)
		if _, err := os.Stat(markerPath); err == nil {
			alreadyMigrated[pair.dst] = true
		} else if errors.Is(err, fs.ErrNotExist) {
			alreadyMigrated[pair.dst] = false
		} else {
			return false, err
		}
	}

	var migratedOrder []string
	migratedSet := make(map[string]bool, 3)
	for _, pair := range pairs {
		if alreadyMigrated[pair.dst] {
			continue
		}
		ok, err := copyTree(pair.src, pair.dst)
		if err != nil {
			return false, err
		}
		if ok && !migratedSet[pair.dst] {
			migratedSet[pair.dst] = true
			migratedOrder = append(migratedOrder, pair.dst)
		}
	}

	migrated := false
	for _, dst := range migratedOrder {
		markerPath := filepath.Join(dst, migratedMarker)
		if err := os.WriteFile(markerPath, []byte("migrated\n"), 0o644); err != nil {
			return migrated, err
		}
		migrated = true
	}

	return migrated, nil
}

func copyTree(src, dst string) (bool, error) {
	srcInfo, err := os.Stat(src)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !srcInfo.IsDir() {
		return false, nil
	}

	if err := os.MkdirAll(dst, 0o755); err != nil {
		return false, err
	}

	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}

		if d.Name() == migratedMarker || isCookieName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		targetPath := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(targetPath, 0o755)
		}

		if !d.Type().IsRegular() {
			return nil
		}

		return copyFile(path, targetPath)
	})
	if err != nil {
		return false, err
	}

	return true, nil
}

func isCookieName(name string) bool {
	return strings.Contains(strings.ToLower(name), "cookie")
}

func copyFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}

	in, err := os.Open(src)
	if err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	defer func() { _ = in.Close() }()

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}

	return out.Close()
}
