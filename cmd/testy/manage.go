package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	syncManifestName = ".testy-sync.json"
	syncPendingName  = ".testy-sync.pending"
)

type syncManifest struct {
	Version string            `json:"version"`
	Files   map[string]string `json:"files"` // destination-relative path -> SHA-256
}

type syncChange struct {
	name   string // module-relative path
	before []byte // nil for a new file
	after  []byte // nil for a deletion
}

type syncPlan []syncChange

// A fresh transaction creates and removes its marker. Only show the net
// changes, including removal of a marker left by an interrupted sync.
func (plan syncPlan) preview() []syncChange {
	if len(plan) > 1 && path.Base(plan[0].name) == syncPendingName {
		return plan[1 : len(plan)-1]
	}
	return plan
}

func sameSyncFile(a, b []byte) bool {
	return (a == nil) == (b == nil) && bytes.Equal(a, b)
}

func syncHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validSyncHash(hash string) bool {
	if len(hash) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

// The manifest is project input, not authority to remove arbitrary files.
// Only accept names that sync itself could have produced, never wrappers.
func validSyncTarget(name string) bool {
	switch name {
	case "test_helpers.go", "test_helpers_test.go", "TESTY_LICENSE", "TESTY_SKILL.md":
		return true
	}
	if !fs.ValidPath(name) {
		return false
	}
	if _, err := cleanDest(name); err != nil {
		return false
	}
	dir, file := path.Split(name)
	if dir == "assert/" && isReservedGeneratedAssertFile(file) {
		return false
	}
	source, ok := strings.CutPrefix(file, "test_")
	return ok && source != ".go" && syncTarget(dir+source) == name
}

func parseSyncManifest(data []byte) (syncManifest, error) {
	var manifest syncManifest
	if data == nil {
		return manifest, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return manifest, err
	}
	if len(bytes.TrimSpace(data[decoder.InputOffset():])) > 0 || manifest.Version == "" || manifest.Files == nil {
		return manifest, fmt.Errorf("invalid sync manifest")
	}
	for name, hash := range manifest.Files {
		if !validSyncTarget(name) {
			return manifest, fmt.Errorf("unsafe managed path %q", name)
		}
		if !validSyncHash(hash) {
			return manifest, fmt.Errorf("invalid SHA-256 for %q", name)
		}
	}
	return manifest, nil
}

// Inspect every component before reading a file. Stat or ReadFile alone would
// follow links, including a dangling link pointing at a future write target.
func readSyncFile(root, name string) ([]byte, error) {
	current := root
	parts := strings.Split(name, "/")
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("refusing to sync through symlink %s", current)
		}
		if i == len(parts)-1 {
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("%s is not a regular file", current)
			}
			return os.ReadFile(current)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%s is not a directory", current)
		}
		if _, err := os.Lstat(filepath.Join(current, "go.mod")); err == nil {
			return nil, fmt.Errorf("refusing to sync into nested module %s", current)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return nil, nil
}

// Verify every component of a directory path without following symlinks or
// crossing into a nested Go module.
func checkSyncDir(root, name string) error {
	current := root
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("refusing to sync through symlink %s", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is not a directory", current)
		}
		if _, err := os.Lstat(filepath.Join(current, "go.mod")); err == nil {
			return fmt.Errorf("refusing to sync into nested module %s", current)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// The marker contains just two SHA-256 lines, never paths or file contents.
// The target digest binds the version and every freshly rendered path/hash.
// The manifest on disk must be the original or the already committed target.
func validateSyncPending(pending, manifest, target []byte) error {
	previous, next, _ := strings.Cut(string(pending), "\n")
	if !validSyncHash(previous) || next != syncHash(target)+"\n" {
		return fmt.Errorf("invalid pending sync or different target; rerun with the same version of testy")
	}
	if !bytes.Equal(manifest, target) && previous != syncHash(manifest) {
		return fmt.Errorf("manifest changed during interrupted sync; restore it before retrying")
	}
	return nil
}

// Plan all writes and deletions before touching the destination. Return the
// proposed diff even on conflicts, but never apply a plan that has an error.
func planSync(cfg syncConfig) (syncPlan, error) {
	if dest, err := cleanDest(cfg.dest); err != nil || dest != cfg.dest {
		return nil, fmt.Errorf("unsafe sync destination %q", cfg.dest)
	}
	manifestPath := path.Join(cfg.dest, syncManifestName)
	data, err := readSyncFile(cfg.moduleRoot, manifestPath)
	if err != nil {
		return nil, err
	}
	old, err := parseSyncManifest(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", manifestPath, err)
	}
	files, err := renderSync(cfg)
	if err != nil {
		return nil, err
	}
	next := syncManifest{Version: cfg.version, Files: make(map[string]string, len(files))}
	names := make([]string, 0, len(files))
	for name, body := range files {
		next.Files[name] = syncHash(body)
		names = append(names, name)
	}
	for name := range old.Files {
		if _, keep := files[name]; !keep {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	// MarshalIndent orders map keys deterministically.
	encoded, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return nil, err
	}
	encoded = append(encoded, '\n')

	pendingPath := path.Join(cfg.dest, syncPendingName)
	pending, err := readSyncFile(cfg.moduleRoot, pendingPath)
	if err != nil {
		return nil, err
	}
	plan := make(syncPlan, 0, len(names)+3)
	if pending != nil {
		if err := validateSyncPending(pending, data, encoded); err != nil {
			return nil, fmt.Errorf("%s: %w", pendingPath, err)
		}
	} else {
		// Reserve the first write until we know whether anything changed.
		plan = append(plan, syncChange{name: pendingPath})
	}

	var conflicts []error
	seen := make(map[string]string, len(names))
	for _, name := range names {
		key := strings.ToLower(name)
		if other, ok := seen[key]; ok {
			return nil, fmt.Errorf("conflicting managed paths %q and %q", other, name)
		}
		seen[key] = name
		rel := path.Join(cfg.dest, name)
		before, err := readSyncFile(cfg.moduleRoot, rel)
		if err != nil {
			return nil, err
		}
		after := files[name]
		changed := !sameSyncFile(before, after)
		// Only a matching transaction can explain a target file that
		// isn't owned by (or differs from) the original manifest.
		if before != nil && (pending == nil || changed) {
			hash, owned := old.Files[name]
			switch {
			case !owned:
				conflicts = append(conflicts, fmt.Errorf("%s already exists and is not managed by testy sync", rel))
			case syncHash(before) != hash:
				conflicts = append(conflicts, fmt.Errorf("%s has local edits; restore it or move your changes to a custom file", rel))
			}
		}
		if changed {
			plan = append(plan, syncChange{name: rel, before: before, after: after})
		}
	}
	// Commit ownership only after all managed writes and stale deletions.
	if !bytes.Equal(data, encoded) {
		plan = append(plan, syncChange{name: manifestPath, before: data, after: encoded})
	}
	if pending == nil {
		if len(plan) == 1 {
			return nil, errors.Join(conflicts...)
		}
		pending = []byte(syncHash(data) + "\n" + syncHash(encoded) + "\n")
		plan[0].after = pending
	}
	plan = append(plan, syncChange{name: pendingPath, before: pending})
	return plan, errors.Join(conflicts...)
}

func applySync(root string, changes []syncChange) error {
	for _, change := range changes {
		current, err := readSyncFile(root, change.name)
		if err != nil {
			return err
		}
		if !sameSyncFile(current, change.before) {
			return fmt.Errorf("%s changed during sync; refusing to overwrite it", change.name)
		}
		name := filepath.Join(root, filepath.FromSlash(change.name))
		if change.after == nil {
			if err := os.Remove(name); err != nil {
				return err
			}
			continue
		}
		if err := writeSyncFile(name, change.after); err != nil {
			return err
		}
	}
	return nil
}

// Replace rather than truncate: a partial write must not damage an existing
// file or change the contents of any hard links outside the destination.
func writeSyncFile(name string, data []byte) error {
	dir := filepath.Dir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".testy-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(0o644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
