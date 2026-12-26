package tool

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const tempNameAttempts = 32

func writeFileAtomic(path string, data []byte, perm os.FileMode) (string, error) {
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	} else if errors.Is(err, fs.ErrNotExist) {
		if dir, dirErr := filepath.EvalSymlinks(filepath.Dir(path)); dirErr == nil {
			target = filepath.Join(dir, filepath.Base(path))
		}
	}

	info, err := os.Stat(target)
	switch {
	case err == nil:
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s is not a regular file", target)
		}
		perm = info.Mode().Perm()
	case errors.Is(err, fs.ErrNotExist):
	default:
		return "", err
	}

	if info != nil {
		probe, err := os.OpenFile(target, os.O_WRONLY, 0)
		if err != nil {
			return "", err
		}
		_ = probe.Close()
	}

	tmpPath, tmp, err := createTempIn(filepath.Dir(target), filepath.Base(target), perm, info != nil)
	if err != nil {
		return "", err
	}
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return target, nil
}

func createTempIn(dir, base string, perm os.FileMode, exactMode bool) (string, *os.File, error) {
	return openTempFile(dir, base, perm, exactMode, rand.Text)
}

func openTempFile(dir, base string, perm os.FileMode, exactMode bool, suffix func() string) (string, *os.File, error) {
	createPerm := perm
	if exactMode {
		createPerm = 0o600
	}
	for range tempNameAttempts {
		tmpPath := filepath.Join(dir, "."+base+"."+suffix()+".tmp")
		tmp, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, createPerm)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		if exactMode {
			if err := tmp.Chmod(perm); err != nil {
				_ = tmp.Close()
				_ = os.Remove(tmpPath)
				return "", nil, err
			}
		}
		return tmpPath, tmp, nil
	}
	return "", nil, fmt.Errorf("no free temp file name for %s in %s after %d attempts", base, dir, tempNameAttempts)
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

type limitedBuffer struct {
	buf     bytes.Buffer
	limit   int64
	exceeds bool
	onLimit func()
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.exceeds {
		return len(p), nil
	}
	remaining := b.limit - int64(b.buf.Len())
	if int64(len(p)) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.exceeds = true
		if b.onLimit != nil {
			b.onLimit()
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}
