package client

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func fileExists(p string) bool { _, err := os.Lstat(p); return err == nil }

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func copyHome(src, dst, from, to string) (int, error) {
	n := 0
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == src {
				return fs.SkipAll
			}
			return err
		}
		rel, _ := filepath.Rel(src, p)
		out := filepath.Join(dst, rel)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(out, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			if fileExists(out) {
				return nil
			}
			t, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if from != "" && strings.HasPrefix(t, from+string(filepath.Separator)) {
				t = to + strings.TrimPrefix(t, from)
			}
			n++
			return os.Symlink(t, out)
		case !info.Mode().IsRegular() || fileExists(out):
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
			return err
		}
		if err := copyFile(p, out, info, from, to); err != nil {
			return err
		}
		n++
		return nil
	})
	return n, err
}

func copyFile(p, out string, info fs.FileInfo, from, to string) error {
	if from != "" && (strings.HasSuffix(p, ".toml") || strings.HasSuffix(p, ".json")) && info.Size() < 1<<20 {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		b = []byte(strings.ReplaceAll(string(b), from+string(filepath.Separator), to+string(filepath.Separator)))
		if err := os.WriteFile(out, b, info.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(out, info.ModTime(), info.ModTime())
	}
	in, err := os.Open(p)
	if err != nil {
		return err
	}
	defer in.Close()
	w, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, in); err != nil {
		w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return os.Chtimes(out, info.ModTime(), info.ModTime())
}

// DefaultServer returns the server URL from the existing login, $HEARTH_SERVER,
// or the installer's server-url hint file.
func DefaultServer(home string) string {
	if cfg, err := LoadConfig(home); err == nil && cfg.Server != "" {
		return cfg.Server
	}
	if s := os.Getenv("HEARTH_SERVER"); s != "" {
		return s
	}
	for _, h := range []string{home, DefaultHome()} {
		if b, err := os.ReadFile(filepath.Join(h, "server-url")); err == nil {
			if s := strings.TrimSpace(string(b)); s != "" {
				return s
			}
		}
	}
	return ""
}
