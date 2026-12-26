package tool

import (
	"bytes"
	"os"
	"path/filepath"
)

func writeFileAtomic(path string, data []byte, perm os.FileMode) (string, error) {
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}
	if info, err := os.Stat(target); err == nil {
		perm = info.Mode().Perm()
	}
	tmpPath, tmp, err := createTempIn(filepath.Dir(target), filepath.Base(target), perm)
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

func createTempIn(dir, base string, perm os.FileMode) (string, *os.File, error) {
	probe, err := os.CreateTemp(dir, "."+base+".*.tmp")
	if err != nil {
		return "", nil, err
	}
	tmpPath := probe.Name()
	_ = probe.Close()
	_ = os.Remove(tmpPath)
	tmp, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return "", nil, err
	}
	return tmpPath, tmp, nil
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
