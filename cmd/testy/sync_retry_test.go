package main

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSyncRefusesIdenticalUnownedFile(t *testing.T) {
	t.Parallel()
	cfg, src := sampleSync(t)
	dir := filepath.Join(cfg.moduleRoot, cfg.dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "TESTY_LICENSE"), string(src["LICENSE"].Data))
	if _, err := planSync(cfg); err == nil || !strings.Contains(err.Error(), "TESTY_LICENSE already exists") {
		t.Fatalf("expected an ownership conflict, got %v", err)
	}
}

func TestSyncResumesPartialInstall(t *testing.T) {
	t.Parallel()
	cfg, _ := sampleSync(t)
	plan, err := planSync(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// A file appears after preflight, partway through the planned writes.
	dir := filepath.Join(cfg.moduleRoot, cfg.dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	collision := filepath.Join(dir, "test_helpers.go")
	writeFile(t, collision, "local helper")
	if err := applySync(cfg.moduleRoot, plan); err == nil || !strings.Contains(err.Error(), "test_helpers.go") {
		t.Fatalf("expected a late collision, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, syncManifestName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("manifest committed before install completed: %v", err)
	}
	partial := filepath.Join(dir, "check/test_foo.go")
	original := readFile(t, partial)
	writeFile(t, partial, "local edits")
	if _, err := planSync(cfg); err == nil || !strings.Contains(err.Error(), "test_foo.go") || !strings.Contains(err.Error(), "test_helpers.go") {
		t.Fatalf("retry missed local files: %v", err)
	}
	if readFile(t, partial) != "local edits" || readFile(t, collision) != "local helper" {
		t.Fatal("retry overwrote local files")
	}
	writeFile(t, partial, original)
	if err := os.Remove(collision); err != nil {
		t.Fatal(err)
	}
	installSync(t, cfg)
	if !strings.Contains(readFile(t, collision), "package testy") || readFile(t, partial) != original {
		t.Fatal("retry did not finish installing the helpers")
	}
	if _, err := os.Stat(filepath.Join(dir, syncPendingName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("pending sync not cleaned up: %v", err)
	}
}

func interruptSyncAfter(t *testing.T, cfg syncConfig, name string) {
	t.Helper()
	plan, err := planSync(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i, step := range plan {
		if step.name == path.Join(cfg.dest, name) {
			if err := applySync(cfg.moduleRoot, plan[:i+1]); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no planned change to %s", name)
}

func TestSyncResumesPartialUpgrade(t *testing.T) {
	t.Parallel()
	cfg, src := sampleSync(t)
	dir := installSync(t, cfg)
	manifest := filepath.Join(dir, syncManifestName)
	old := readFile(t, manifest)
	cfg.version = "v2.0.0"
	src["assert/bar.go"] = &fstest.MapFile{Data: []byte("package assert\nconst Bar = 2\n")}
	src["check/foo.go"].Data = []byte("package check\nconst V = 2\n")
	delete(src, "check/foo_test.go")
	src["common/t.go"].Data = []byte("package common\nconst T = 2\n")
	interruptSyncAfter(t, cfg, "check/test_foo_test.go")
	if _, err := os.Stat(filepath.Join(dir, "check/test_foo_test.go")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stale test not deleted: %v", err)
	}
	if readFile(t, manifest) != old {
		t.Fatal("manifest changed before the final write")
	}
	updated := filepath.Join(dir, "check/test_foo.go")
	target := readFile(t, updated)
	writeFile(t, updated, "local edits")
	if _, err := planSync(cfg); err == nil || !strings.Contains(err.Error(), "test_foo.go has local edits") {
		t.Fatalf("retry accepted edits to an upgraded file: %v", err)
	}
	writeFile(t, updated, target)
	interruptSyncAfter(t, cfg, syncManifestName)
	committed := readFile(t, manifest)
	if !strings.Contains(committed, cfg.version) || strings.Contains(committed, "test_foo_test.go") {
		t.Fatalf("wrong committed manifest: %s", committed)
	}
	installSync(t, cfg)
	if readFile(t, manifest) != committed || !strings.Contains(readFile(t, filepath.Join(dir, "common/test_t.go")), "const T = 2") {
		t.Fatal("retry after commit did not preserve the upgraded tree")
	}
	if plan, err := planSync(cfg); err != nil || len(plan) != 0 {
		t.Fatalf("upgrade still pending after retry: %v, %v", plan, err)
	}
}

func TestSyncPendingBindsBothManifests(t *testing.T) {
	t.Parallel()
	cfg, src := sampleSync(t)
	dir := installSync(t, cfg)
	cfg.version = "v2.0.0"
	src["check/foo.go"].Data = []byte("package check\nconst V = 2\n")
	interruptSyncAfter(t, cfg, "check/test_foo.go")
	marker := filepath.Join(dir, syncPendingName)
	manifest := filepath.Join(dir, syncManifestName)
	pending, old := readFile(t, marker), readFile(t, manifest)
	other := cfg
	other.version = "v3.0.0"
	if _, err := planSync(other); err == nil {
		t.Fatal("resumed with a different version")
	}
	delete(src, "check/foo_test.go")
	if _, err := planSync(cfg); err == nil {
		t.Fatal("resumed with different sources at the same version")
	}
	src["check/foo_test.go"] = &fstest.MapFile{Data: []byte("package check_test\n")}
	writeFile(t, manifest, strings.Replace(old, "v1.0.0", "v1.0.1", 1))
	if _, err := planSync(cfg); err == nil {
		t.Fatal("resumed with a changed base manifest")
	}
	writeFile(t, manifest, old)
	writeFile(t, marker, pending+"../extra\n")
	if _, err := planSync(cfg); err == nil {
		t.Fatal("accepted malformed pending metadata")
	}
	writeFile(t, marker, pending)
	installSync(t, cfg)
}
