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

const syncManifestName = ".testy-sync.json"

type syncManifest struct {
	Version string            `json:"version"`
	Files   map[string]string `json:"files"` // destination-relative path -> SHA-256
}

type syncChange struct {
	name   string // module-relative path
	before []byte // nil for a new file
	after  []byte // nil for a deletion
}

func syncHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// The manifest is project input, not authority to remove arbitrary files.
// Only accept names that sync itself could have produced, never wrappers.
func validSyncTarget(name string) bool {
	switch name {
	case "test_helpers.go", "TESTY_LICENSE", "TESTY_SKILL.md":
		return true
	}
	if !fs.ValidPath(name) || strings.EqualFold(name, "assert/test_generated.go") {
		return false
	}
	if _, err := cleanDest(name); err != nil {
		return false
	}
	dir, file := path.Split(name)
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
		if _, err := hex.DecodeString(hash); len(hash) != 2*sha256.Size || err != nil {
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

// Plan all writes and deletions before touching the destination. Return the
// proposed diff even on conflicts, but never apply a plan that has an error.
func planSync(cfg syncConfig) ([]syncChange, error) {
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

	var changes []syncChange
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
		if before != nil {
			hash, owned := old.Files[name]
			switch {
			case !owned:
				conflicts = append(conflicts, fmt.Errorf("%s already exists and is not managed by testy sync", rel))
			case syncHash(before) != hash:
				conflicts = append(conflicts, fmt.Errorf("%s has local edits; restore it or move your changes to a custom file", rel))
			}
		}
		after := files[name]
		if (before == nil) != (after == nil) || !bytes.Equal(before, after) {
			changes = append(changes, syncChange{name: rel, before: before, after: after})
		}
	}
	// Commit ownership last. MarshalIndent orders map keys deterministically.
	encoded, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return nil, err
	}
	encoded = append(encoded, '\n')
	if !bytes.Equal(data, encoded) {
		changes = append(changes, syncChange{name: manifestPath, before: data, after: encoded})
	}
	return changes, errors.Join(conflicts...)
}

func applySync(root string, changes []syncChange) error {
	for _, change := range changes {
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
