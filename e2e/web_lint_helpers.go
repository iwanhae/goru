//go:build e2e

package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"
)

func stageWebLintCopy(t *testing.T, webDir string, violations map[string]string) string {
	t.Helper()
	lintCopy := t.TempDir()
	rootFiles := fstest.MapFS{}
	for _, name := range []string{
		"package.json",
		"package-lock.json",
		"eslint.config.js",
		"stylelint.config.mjs",
		"vite.config.ts",
		"tsconfig.json",
		"tsconfig.node.json",
	} {
		data, err := os.ReadFile(filepath.Join(webDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		rootFiles[name] = &fstest.MapFile{Data: append([]byte(violations[name]), data...)}
	}
	if err := os.CopyFS(lintCopy, rootFiles); err != nil {
		t.Fatalf("copy the web root files: %v", err)
	}
	source, err := fs.Sub(os.DirFS(webDir), "src")
	if err != nil {
		t.Fatalf("open the web/src tree: %v", err)
	}
	if err := os.CopyFS(filepath.Join(lintCopy, "src"), source); err != nil {
		t.Fatalf("copy the web/src tree: %v", err)
	}
	tests, err := fs.Sub(os.DirFS(webDir), "test")
	if err != nil {
		t.Fatalf("open the web/test tree: %v", err)
	}
	if err := os.CopyFS(filepath.Join(lintCopy, "test"), tests); err != nil {
		t.Fatalf("copy the web/test tree: %v", err)
	}
	stampInfo, err := os.Stat(filepath.Join(webDir, "node_modules", ".package-lock.json"))
	if err != nil {
		t.Fatalf("stat node_modules install stamp: %v", err)
	}
	older := stampInfo.ModTime().Add(-time.Hour)
	setFixtureFileMtime(t, filepath.Join(lintCopy, "package.json"), older)
	setFixtureFileMtime(t, filepath.Join(lintCopy, "package-lock.json"), older)
	if err := os.Symlink(filepath.Join(webDir, "node_modules"), filepath.Join(lintCopy, "node_modules")); err != nil {
		t.Fatalf("link node_modules into the lint copy: %v", err)
	}
	return lintCopy
}
