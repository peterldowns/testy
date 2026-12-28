package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func pairModule(t *testing.T, dest string) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/app\n\ngo 1.21\n")
	dir := filepath.Join(root, dest)
	for _, sub := range []string{"check", "assert"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(filepath.Join(dir, "check")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(old); err != nil {
			t.Fatal(err)
		}
	})
	return dir
}

func snapshotGenerated(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "assert"))
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string)
	for _, entry := range entries {
		if isGeneratedPairFile(entry.Name()) {
			out[entry.Name()] = readFile(t, filepath.Join(dir, "assert", entry.Name()))
		}
	}
	return out
}

func crossBuildPkg(t *testing.T, dir, pkg, goos, goarch, cgo, tags string) {
	t.Helper()
	args := []string{"build"}
	if tags != "" {
		args = append(args, "-tags="+tags)
	}
	args = append(args, pkg)
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GOWORK=off",
		"GOFLAGS=",
		"GOOS="+goos,
		"GOARCH="+goarch,
		"CGO_ENABLED="+cgo,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s (%s/%s cgo=%s tags=%s): %v\n%s", pkg, goos, goarch, cgo, tags, err, out)
	}
}

func TestGeneratePairs(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir := pairModule(t, "internal/testy")
	for _, sub := range []string{"left", "right"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, sub, "value.go"), "package value\ntype Item int\n")
	}
	const base = `package check

type Recorder struct{ Helpers, Stops int }
func (r *Recorder) Helper() { r.Helpers++ }
func (r *Recorder) FailNow() { r.Stops++ }
type Flag = bool
func Existing[T ~int](t *Recorder, n T) Flag { return n > 0 }
func (r *Recorder) Method() bool { return true }
func Other() (bool, error) { return true, nil }
`
	writeFile(t, filepath.Join(dir, "check/base.go"), base)
	custom := filepath.Join(dir, "check/custom.go")
	writeFile(t, custom, `package check
import (
	a "example.com/app/internal/testy/left"
	b "example.com/app/internal/testy/right"
)
type Local[T any] struct { V T }
func Same[T ~int | ~int64, S ~[]T, Extra any](check *Recorder, x, y S, item Local[T], i a.Item, opts ...b.Item) (ok bool) {
	return x[0] == y[0] && x[0] == item.V && int(i) == len(opts)
}
func Unnamed(*Recorder, int) bool { return false }
`)
	const manual = `package assert
import c "example.com/app/internal/testy/check"
type Alias = c.Recorder
func Existing[V ~int](r *Alias, value V) { r.Helper() }
`
	hand := filepath.Join(dir, "assert/custom.go")
	writeFile(t, hand, manual)
	if err := runLint(nil); err == nil || !strings.Contains(err.Error(), "assert.Same") {
		t.Fatalf("expected missing Same, got %v", err)
	}
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	generated := filepath.Join(dir, "assert/test_generated_custom.go")
	snap := snapshotGenerated(t, dir)
	if len(snap) != 1 || snap["test_generated_custom.go"] == "" {
		t.Fatalf("expected only test_generated_custom.go, got %v", snap)
	}
	first := readFile(t, generated)
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	if readFile(t, generated) != first || readFile(t, hand) != manual {
		t.Fatal("re-generation changed the output or the handwritten assertion")
	}
	if err := runLint(nil); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "assert/consumer_test.go"), `package assert
import (
	"testing"
	"example.com/app/internal/testy/check"
)
func TestConsumer(t *testing.T) {
	r := new(check.Recorder)
	Same[int, []int, string](r, []int{1}, []int{1}, check.Local[int]{V:1}, 2, 0, 0)
	if r.Helpers != 1 || r.Stops != 0 { t.Fatalf("pass: %+v", r) }
	Same[int, []int, string](r, []int{1}, []int{2}, check.Local[int]{V:1}, 0)
	Unnamed(r, 1)
	if r.Helpers != 3 || r.Stops != 2 { t.Fatalf("fail: %+v", r) }
}
`)
	cmd := exec.Command("go", "test", "./assert")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("consumer: %v\n%s", err, out)
	}

	// An obsolete wrapper and a handwritten replacement both invalidate the
	// current package. Neither should prevent regeneration.
	writeFile(t, custom, "package check\nfunc Unnamed(*Recorder, int) bool { return false }\n")
	const replacement = manual + "func Unnamed(r *Alias, n int) { r.Helper() }\n"
	writeFile(t, hand, replacement)
	if err := runLint(nil); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale wrappers, got %v", err)
	}
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(generated); !os.IsNotExist(err) || readFile(t, hand) != replacement {
		t.Fatal("expected only the handwritten replacement to remain")
	}
	if err := runLint(nil); err != nil {
		t.Fatal(err)
	}
}

func TestPairMismatch(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir := pairModule(t, ".")
	writeFile(t, filepath.Join(dir, "check/check.go"), `package check
func Match[T ~int](t int, values ...T) bool { return true }
`)
	for _, sig := range []string{
		"[V any](t int, values ...V)",
		"[V ~int](t int, values []V)",
		"[V ~int](t string, values ...V)",
		"[V ~int](t int, values ...V) bool",
	} {
		writeFile(t, filepath.Join(dir, "assert/assert.go"), "package assert\nfunc Match"+sig+" { panic(0) }\n")
		if err := runLint([]string{"."}); err == nil || !strings.Contains(err.Error(), "assert.Match") {
			t.Errorf("lint %s: expected signature mismatch, got %v", sig, err)
		}
	}
	if err := runGenerate([]string{"."}); err == nil || !strings.Contains(err.Error(), "assert.Match") {
		t.Fatalf("expected generation to reject mismatched assertion, got %v", err)
	}
}

func TestGenerateProtectsEdits(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir := pairModule(t, "custom")
	args := []string{"custom"}
	writeFile(t, filepath.Join(dir, "check/check.go"), `package check
type T interface { Helper(); FailNow() }
func Pass(t T) bool { return true }
`)
	writeFile(t, filepath.Join(dir, "assert/assert.go"), "package assert\n")
	if err := runGenerate(args); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "assert/test_generated_check.go")
	for _, body := range []string{readFile(t, name) + "// local edit\n", "package assert\nfunc Mine() {}\n"} {
		writeFile(t, name, body)
		if err := runLint(args); err == nil {
			t.Error("lint accepted modified output")
		}
		if err := runGenerate(args); err == nil || readFile(t, name) != body {
			t.Error("generation failed to protect local edits")
		}
	}
}

func TestGenerateWorkspaceAndHardLinks(t *testing.T) {
	dir := pairModule(t, "internal/testy")
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "go.mod"), "module example.com/other\n\ngo 1.21\n")
	work := filepath.Join(other, "go.work")
	writeFile(t, work, "go 1.21\n\nuse .\n")
	t.Setenv("GOWORK", work)

	check := filepath.Join(dir, "check/check.go")
	const base = `package check
type T interface { Helper(); FailNow() }
func Pass(t T) bool { return true }
`
	writeFile(t, check, base)
	writeFile(t, filepath.Join(dir, "assert/assert.go"), "package assert\n")
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "assert/test_generated_check.go")
	before := readFile(t, output)
	link := filepath.Join(other, "saved.go")
	if err := os.Link(output, link); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	writeFile(t, check, base+"func More(t T) bool { return false }\n")
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	if readFile(t, link) != before || !strings.Contains(readFile(t, output), "func More(") {
		t.Fatal("regeneration must replace only the generated file, not its hard link")
	}
	if err := runLint(nil); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateRejectsSymlinkParents(t *testing.T) {
	t.Setenv("GOWORK", "off")
	for _, rel := range []string{"internal", "internal/testy", "internal/testy/assert", "internal/testy/assert/test_generated_check.go"} {
		t.Run(rel, func(t *testing.T) {
			t.Setenv("GOFLAGS", "")
			dir := pairModule(t, "internal/testy")
			root := filepath.Dir(filepath.Dir(dir))
			if err := os.Chdir(root); err != nil {
				t.Fatal(err)
			}
			check := filepath.Join(dir, "check/check.go")
			writeFile(t, check, `package check
type T interface { Helper(); FailNow() }
func Pass(t T) bool { return true }
`)
			writeFile(t, filepath.Join(dir, "assert/assert.go"), "package assert\n")
			if err := runGenerate(nil); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(dir, "assert/test_generated_check.go")
			before := readFile(t, output)
			writeFile(t, check, "package check\n") // would delete the output
			link := filepath.Join(root, rel)
			outside := filepath.Join(t.TempDir(), "outside")
			if err := os.Rename(link, outside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			for _, command := range []string{"lint", "generate"} {
				if err := runPairs(command, nil); err == nil || !strings.Contains(err.Error(), "symlink") {
					t.Errorf("%s: expected refusal at %s, got %v", command, rel, err)
				}
				if readFile(t, output) != before {
					t.Fatalf("%s modified output through %s", command, rel)
				}
			}
		})
	}
}

func TestPairBuildConstraints(t *testing.T) {
	t.Setenv("CGO_ENABLED", "0")
	for _, tc := range []struct {
		name         string
		header       string
		bodyExtra    string
		assertHeader string
		wantHeader   string
		buildTarget  struct{ os, arch, cgo, tags string }
		skipCrossCgo bool
	}{
		{
			name:         "custom_linux.go",
			assertHeader: "//go:build linux\n\n",
			buildTarget:  struct{ os, arch, cgo, tags string }{"linux", "amd64", "0", ""},
		},
		{
			name:         "custom_amd64.go",
			assertHeader: "//go:build amd64\n\n",
			buildTarget:  struct{ os, arch, cgo, tags string }{"linux", "amd64", "0", ""},
		},
		{
			name:         "custom_linux_amd64.go",
			assertHeader: "//go:build linux && amd64\n\n",
			buildTarget:  struct{ os, arch, cgo, tags string }{"linux", "amd64", "0", ""},
		},
		{
			name:         "custom.go",
			header:       "//go:build feature\n\n",
			assertHeader: "//go:build feature\n\n",
			wantHeader:   "//go:build feature\n\npackage assert\n",
			buildTarget:  struct{ os, arch, cgo, tags string }{"linux", "amd64", "0", "feature"},
		},
		{
			name:         "legacy.go",
			header:       "// +build feature\n\n",
			assertHeader: "//go:build feature\n\n",
			wantHeader:   "//go:build feature\n// +build feature\n\npackage assert\n",
			buildTarget:  struct{ os, arch, cgo, tags string }{"linux", "amd64", "0", "feature"},
		},
		{
			name:         "reordered_or.go",
			header:       "//go:build linux || darwin\n\n",
			assertHeader: "//go:build darwin || linux\n\n",
			wantHeader:   "//go:build linux || darwin\n\npackage assert\n",
			buildTarget:  struct{ os, arch, cgo, tags string }{"darwin", "arm64", "0", ""},
		},
		{
			name:         "cgo_tag.go",
			header:       "//go:build linux && cgo\n\n",
			assertHeader: "//go:build cgo && linux\n\n",
			wantHeader:   "//go:build linux && cgo\n\npackage assert\n",
			buildTarget:  struct{ os, arch, cgo, tags string }{"linux", "amd64", "1", ""},
		},
		{
			name:         "cgo_import.go",
			header:       "//go:build linux\n\n",
			bodyExtra:    "import \"C\"\n",
			assertHeader: "//go:build linux && cgo\n\n",
			wantHeader:   "//go:build linux && cgo\n\npackage assert\n",
			skipCrossCgo: true,
		},
		{
			name:         "cgo_only.go",
			bodyExtra:    "import \"C\"\n",
			assertHeader: "//go:build cgo\n\n",
			wantHeader:   "//go:build cgo\n\npackage assert\n",
			skipCrossCgo: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := pairModule(t, "internal/testy")
			const base = `package check
type T interface { Helper(); FailNow() }
type Flag = bool
`
			common := filepath.Join(dir, "check/common.go")
			writeFile(t, common, base+"func Old(t T) bool { return true }\n")
			writeFile(t, filepath.Join(dir, "assert/common.go"), "package assert\n")
			if err := runGenerate(nil); err != nil {
				t.Fatal(err)
			}
			oldOutput := filepath.Join(dir, "assert/test_generated_common.go")
			before := readFile(t, oldOutput)

			// Replace unconditional Old with constrained Optional.
			writeFile(t, common, base)
			writeFile(t, filepath.Join(dir, "check", tc.name), tc.header+"package check\n"+tc.bodyExtra+"func Optional(t T) Flag { return true }\n")

			builds := []struct{ os, arch, flags string }{
				{"windows", "arm64", ""},
				{"linux", "amd64", "-tags=feature"},
			}
			for _, target := range builds {
				t.Setenv("GOOS", target.os)
				t.Setenv("GOARCH", target.arch)
				t.Setenv("GOFLAGS", target.flags)
				err := runLint(nil)
				if err == nil || !strings.Contains(err.Error(), "stale") || !strings.Contains(err.Error(), "assert.Optional") {
					t.Fatalf("%s: expected stale + missing Optional from lint, got %v", target.os, err)
				}
				if readFile(t, oldOutput) != before {
					t.Fatalf("%s: lint modified disk", target.os)
				}
			}

			// Generate from the INACTIVE target first; must remove stale
			// test_generated_common.go and write assert/test_generated_<name>.
			t.Setenv("GOOS", "windows")
			t.Setenv("GOARCH", "arm64")
			t.Setenv("GOFLAGS", "")
			if err := runGenerate(nil); err != nil {
				t.Fatalf("inactive generate: %v", err)
			}
			if _, err := os.Stat(oldOutput); !os.IsNotExist(err) {
				t.Fatalf("stale %s was not removed", oldOutput)
			}
			wantName := pairFilePrefix + tc.name
			firstSnap := snapshotGenerated(t, dir)
			if len(firstSnap) != 1 || firstSnap[wantName] == "" {
				t.Fatalf("expected only %s, got %v", wantName, firstSnap)
			}
			body := firstSnap[wantName]
			if tc.wantHeader != "" && !strings.Contains(body, tc.wantHeader) {
				t.Fatalf("missing expected header %q in:\n%s", tc.wantHeader, body)
			}
			if tc.wantHeader == "" && strings.Contains(body, "//go:build") {
				t.Fatalf("unexpected //go:build when filename already constrains %s:\n%s", wantName, body)
			}
			if !strings.Contains(body, "func Optional(t check.T)") {
				t.Fatalf("missing wrapper Optional in:\n%s", body)
			}

			// Re-generating and linting on both targets must never flip output.
			for _, target := range builds {
				t.Setenv("GOOS", target.os)
				t.Setenv("GOARCH", target.arch)
				t.Setenv("GOFLAGS", target.flags)
				if err := runLint(nil); err != nil {
					t.Fatalf("%s lint: %v", target.os, err)
				}
				if err := runGenerate(nil); err != nil {
					t.Fatalf("%s generate: %v", target.os, err)
				}
				if !maps.Equal(snapshotGenerated(t, dir), firstSnap) {
					t.Fatalf("%s: output flipped across targets", target.os)
				}
			}

			// Cross-compile assert on both matching and non-matching targets.
			crossBuildPkg(t, dir, "./assert", "windows", "arm64", "0", "")
			if !tc.skipCrossCgo {
				bt := tc.buildTarget
				crossBuildPkg(t, dir, "./assert", bt.os, bt.arch, bt.cgo, bt.tags)
			}

			// Providing a matching handwritten assertion makes the generated file stale and cleans it up.
			writeFile(t, filepath.Join(dir, "assert/handwritten.go"), tc.assertHeader+`package assert
import "example.com/app/internal/testy/check"
func Optional(t check.T) { if !check.Optional(t) { t.FailNow() } }
`)
			for _, target := range builds {
				t.Setenv("GOOS", target.os)
				t.Setenv("GOARCH", target.arch)
				t.Setenv("GOFLAGS", target.flags)
				if err := runLint(nil); err == nil || !strings.Contains(err.Error(), "stale") {
					t.Fatalf("%s: expected stale generated file after handwritten override, got %v", target.os, err)
				}
			}
			if err := runGenerate(nil); err != nil {
				t.Fatalf("cleanup after handwritten override: %v", err)
			}
			if snap := snapshotGenerated(t, dir); len(snap) != 0 {
				t.Fatalf("expected all generated files cleaned up, got %v", snap)
			}
			for _, target := range builds {
				t.Setenv("GOOS", target.os)
				t.Setenv("GOARCH", target.arch)
				t.Setenv("GOFLAGS", target.flags)
				if err := runLint(nil); err != nil {
					t.Fatalf("%s lint after override: %v", target.os, err)
				}
			}
		})
	}
}

func TestPairUnconstrainedAmbiguousFilenames(t *testing.T) {
	t.Setenv("CGO_ENABLED", "0")
	dir := pairModule(t, "internal/testy")
	writeFile(t, filepath.Join(dir, "check/common.go"), `package check
type T interface { Helper(); FailNow() }
`)
	// linux.go, amd64.go, and test.go are unconstrained in Go.
	// linux_amd64.go is constrained ONLY to amd64 (not linux!).
	writeFile(t, filepath.Join(dir, "check/linux.go"), `package check
func FromLinux(t T) bool { return true }
`)
	writeFile(t, filepath.Join(dir, "check/amd64.go"), `package check
func FromAmd64(t T) bool { return true }
`)
	writeFile(t, filepath.Join(dir, "check/linux_amd64.go"), `package check
func FromLinuxAmd64(t T) bool { return true }
`)
	writeFile(t, filepath.Join(dir, "check/test.go"), `package check
func FromTest(t T) bool { return true }
`)
	writeFile(t, filepath.Join(dir, "assert/common.go"), "package assert\n")

	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	snap := snapshotGenerated(t, dir)
	wantFiles := []string{
		"test_generated_.linux.go",
		"test_generated_.amd64.go",
		"test_generated_.linux_amd64.go",
		"test_generated_.test.go",
	}
	if len(snap) != len(wantFiles) {
		t.Fatalf("expected %d generated files (%v), got %v", len(wantFiles), wantFiles, snap)
	}
	for _, name := range wantFiles {
		if snap[name] == "" {
			t.Fatalf("missing generated file %s", name)
		}
	}
	if strings.Contains(snap["test_generated_.linux.go"], "//go:build") {
		t.Fatalf("linux.go should remain unconstrained:\n%s", snap["test_generated_.linux.go"])
	}
	if !strings.Contains(snap["test_generated_.linux_amd64.go"], "//go:build amd64\n\npackage assert\n") {
		t.Fatalf("linux_amd64.go should preserve only amd64 constraint:\n%s", snap["test_generated_.linux_amd64.go"])
	}

	// Build a real consumer package calling the wrappers across platforms.
	if err := os.Mkdir(filepath.Join(dir, "consumer"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "consumer/all.go"), `package consumer
import (
	"example.com/app/internal/testy/assert"
	"example.com/app/internal/testy/check"
)
func UseAll(t check.T) {
	assert.FromLinux(t)
	assert.FromAmd64(t)
	assert.FromTest(t)
}
`)
	writeFile(t, filepath.Join(dir, "consumer/use_amd64.go"), `package consumer
import (
	"example.com/app/internal/testy/assert"
	"example.com/app/internal/testy/check"
)
func UseAmd64(t check.T) {
	assert.FromLinuxAmd64(t)
}
`)
	for _, target := range []struct{ os, arch string }{
		{"windows", "amd64"},
		{"darwin", "amd64"},
		{"darwin", "arm64"},
		{"linux", "amd64"},
		{"linux", "arm64"},
	} {
		crossBuildPkg(t, dir, "./consumer", target.os, target.arch, "0", "")
		t.Setenv("GOOS", target.os)
		t.Setenv("GOARCH", target.arch)
		if err := runLint(nil); err != nil {
			t.Fatalf("lint (%s/%s): %v", target.os, target.arch, err)
		}
	}
}

func TestPairCurrentTargetValidation(t *testing.T) {
	t.Setenv("CGO_ENABLED", "0")
	dir := pairModule(t, "internal/testy")
	writeFile(t, filepath.Join(dir, "check/check.go"), `package check
type T interface { Helper(); FailNow() }
func Always(t T) bool { return true }
`)
	writeFile(t, filepath.Join(dir, "assert/only_linux.go"), `package assert
import "example.com/app/internal/testy/check"
func Always(t check.T) { t.Helper() }
`)

	// On linux, handwritten assert/only_linux.go conflicts with the generated
	// wrapper for unconditional check/check.go; go/types catches redeclaration
	// before writing anything.
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "amd64")
	for _, command := range []string{"generate", "lint"} {
		if err := runPairs(command, nil); err == nil || !strings.Contains(err.Error(), "Always") {
			t.Fatalf("linux/%s: expected redeclaration error for Always, got %v", command, err)
		}
		if snap := snapshotGenerated(t, dir); len(snap) != 0 {
			t.Fatalf("linux/%s: wrote files despite validation failure: %v", command, snap)
		}
	}
}

func TestPairOnlyConstrainedFiles(t *testing.T) {
	t.Setenv("GOOS", "windows")
	t.Setenv("GOARCH", "amd64")
	t.Setenv("CGO_ENABLED", "0")
	dir := pairModule(t, "internal/testy")
	writeFile(t, filepath.Join(dir, "check/check_linux.go"), `package check
type T interface { Helper(); FailNow() }
func Platform(t T, n int) bool { return n > 0 }
func Other() string { return "" }
`)
	if err := runLint(nil); err == nil || !strings.Contains(err.Error(), "assert.Platform") {
		t.Fatalf("expected missing assert.Platform, got %v", err)
	}
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	snap := snapshotGenerated(t, dir)
	const wantName = "test_generated_check_linux.go"
	if len(snap) != 1 || snap[wantName] == "" {
		t.Fatalf("expected only %s, got %v", wantName, snap)
	}
	if strings.Contains(snap[wantName], "Other") {
		t.Fatalf("unexpected wrapper for non-bool Other:\n%s", snap[wantName])
	}
	if err := runLint(nil); err != nil {
		t.Fatal(err)
	}
	crossBuildPkg(t, dir, "./assert", "linux", "amd64", "0", "")

	// On the active target, a constrained non-check predicate (without Helper/FailNow)
	// is rejected unless overridden by a matching handwritten assertion.
	writeFile(t, filepath.Join(dir, "check/check_linux.go"), `package check
func Platform(n int) bool { return n > 0 }
`)
	t.Setenv("GOOS", "linux")
	for _, command := range []string{"generate", "lint"} {
		if err := runPairs(command, nil); err == nil || !strings.Contains(err.Error(), "Helper()") {
			t.Fatalf("%s: expected Helper() diagnostic, got %v", command, err)
		}
	}
	writeFile(t, filepath.Join(dir, "assert/assert_linux.go"), "package assert\nfunc Platform(n int) {}\n")
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	if snap := snapshotGenerated(t, dir); len(snap) != 0 {
		t.Fatalf("expected generated file removed after handwritten override, got %v", snap)
	}
	if err := runLint(nil); err != nil {
		t.Fatal(err)
	}
}

func TestPairInactiveImportedBoolAlias(t *testing.T) {
	t.Setenv("CGO_ENABLED", "0")
	dir := pairModule(t, "internal/testy")
	if err := os.Mkdir(filepath.Join(dir, "flags"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "flags/flags.go"), `package flags
type Flag = bool
type Count = int
type NotBool int
type NamedBool bool
`)
	if err := os.Mkdir(filepath.Join(dir, "linuxonly"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "linuxonly/linuxonly_linux.go"), `package linuxonly
type Flag = bool
type Info struct{ FD int }
`)
	if err := os.Mkdir(filepath.Join(dir, "mixed"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "mixed/mixed.go"), `package mixed
type Other int
`)
	writeFile(t, filepath.Join(dir, "mixed/mixed_linux.go"), `package mixed
type Flag = bool
`)
	writeFile(t, filepath.Join(dir, "check/common.go"), `package check
type T interface { Helper(); FailNow() }
func Always(t T) bool { return true }
`)
	writeFile(t, filepath.Join(dir, "assert/common.go"), "package assert\n")
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	unconditionalOutput := filepath.Join(dir, "assert/test_generated_common.go")
	before := readFile(t, unconditionalOutput)

	writeFile(t, filepath.Join(dir, "check/linux_checks.go"), `//go:build linux

package check

import (
	"syscall"

	"example.com/app/internal/testy/flags"
	"example.com/app/internal/testy/linuxonly"
	"example.com/app/internal/testy/mixed"
	mf "example.com/app/internal/testy/mixed"
)

func Imported(t T, n flags.Count) flags.Flag { return n > 0 }
func TargetOnly(t T, info linuxonly.Info, st syscall.Stat_t) linuxonly.Flag { return info.FD > 0 && st.Size >= 0 }
func Mixed(t T) mixed.Flag { return true }
func MixedAliased[V ~int](t T, vals ...V) mf.Flag { return len(vals) > 0 }
func HelperInt() flags.NotBool { return 0 }
func HelperNamed() flags.NamedBool { return false }
func HelperMixed() mixed.Other { return 0 }
`)
	writeFile(t, filepath.Join(dir, "check/linux_dot.go"), `//go:build linux

package check

import . "example.com/app/internal/testy/flags"

func DotBool(t T, n Count) Flag { return n > 0 }
func DotHelper() NotBool { return 0 }
`)

	// Run on INACTIVE host target (windows/amd64).
	t.Setenv("GOOS", "windows")
	t.Setenv("GOARCH", "amd64")
	t.Setenv("GOFLAGS", "")
	err := runLint(nil)
	if err == nil || !strings.Contains(err.Error(), "assert.Imported") || !strings.Contains(err.Error(), "assert.TargetOnly") {
		t.Fatalf("expected missing inactive checks from lint, got %v", err)
	}
	if readFile(t, unconditionalOutput) != before {
		t.Fatal("lint modified unconditional output")
	}
	if err := runGenerate(nil); err != nil {
		t.Fatalf("inactive generate: %v", err)
	}
	winSnap := snapshotGenerated(t, dir)
	if len(winSnap) != 3 || winSnap["test_generated_common.go"] != before || winSnap["test_generated_linux_checks.go"] == "" || winSnap["test_generated_linux_dot.go"] == "" {
		t.Fatalf("unexpected generated files: %v", winSnap)
	}
	linuxBody := winSnap["test_generated_linux_checks.go"]
	for _, want := range []string{
		"//go:build linux\n\npackage assert\n",
		"func Imported(",
		"func TargetOnly(",
		"syscall.Stat_t",
		"linuxonly.Info",
		"func Mixed(",
		"func MixedAliased[V ~int](",
	} {
		if !strings.Contains(linuxBody, want) {
			t.Errorf("missing %q in generated linux file:\n%s", want, linuxBody)
		}
	}
	for _, unwanted := range []string{"HelperInt", "HelperNamed", "HelperMixed"} {
		if strings.Contains(linuxBody, unwanted) {
			t.Errorf("unexpected non-bool helper %q in generated linux file:\n%s", unwanted, linuxBody)
		}
	}
	dotBody := winSnap["test_generated_linux_dot.go"]
	if !strings.Contains(dotBody, "func DotBool(t check.T, n flags.Count)") || strings.Contains(dotBody, "DotHelper") {
		t.Errorf("unexpected generated dot file:\n%s", dotBody)
	}
	if err := runLint(nil); err != nil {
		t.Fatalf("windows lint: %v", err)
	}

	// Switch to ACTIVE target (linux/amd64): output must remain byte-for-byte identical.
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "amd64")
	if err := runLint(nil); err != nil {
		t.Fatalf("linux lint: %v", err)
	}
	if err := runGenerate(nil); err != nil {
		t.Fatalf("linux generate: %v", err)
	}
	if !maps.Equal(snapshotGenerated(t, dir), winSnap) {
		t.Fatal("generated output changed between windows and linux targets")
	}

	// Cross-compile assert on both linux and windows.
	crossBuildPkg(t, dir, "./assert", "linux", "amd64", "0", "")
	crossBuildPkg(t, dir, "./assert", "windows", "amd64", "0", "")
}

func TestPairDisjointSameNameDifferentSignatures(t *testing.T) {
	t.Setenv("CGO_ENABLED", "0")
	dir := pairModule(t, "internal/testy")
	writeFile(t, filepath.Join(dir, "check/common.go"), `package check
type T interface { Helper(); FailNow() }
`)
	writeFile(t, filepath.Join(dir, "check/stat_linux.go"), `package check
import "syscall"
func Stat(t T, st syscall.Stat_t) bool { return st.Size >= 0 }
`)
	writeFile(t, filepath.Join(dir, "check/stat_windows.go"), `package check
import "syscall"
func Stat(t T, attr syscall.Win32FileAttributeData, label string) bool { return label != "" && attr.FileSizeLow == 0 }
`)
	writeFile(t, filepath.Join(dir, "check/mode_on.go"), `//go:build feature

package check
func Mode[V ~int](t T, vals ...V) bool { return len(vals) > 0 }
`)
	writeFile(t, filepath.Join(dir, "check/mode_off.go"), `//go:build !feature

package check
func Mode(t T, s string) bool { return s != "" }
`)
	writeFile(t, filepath.Join(dir, "assert/common.go"), "package assert\n")

	t.Setenv("GOOS", "darwin")
	t.Setenv("GOARCH", "arm64")
	t.Setenv("GOFLAGS", "")
	if err := runGenerate(nil); err != nil {
		t.Fatalf("generate: %v", err)
	}
	snap := snapshotGenerated(t, dir)
	wantFiles := []string{
		"test_generated_stat_linux.go",
		"test_generated_stat_windows.go",
		"test_generated_mode_on.go",
		"test_generated_mode_off.go",
	}
	if len(snap) != len(wantFiles) {
		t.Fatalf("expected %d generated files (%v), got %d", len(wantFiles), wantFiles, len(snap))
	}
	for _, name := range wantFiles {
		if snap[name] == "" {
			t.Fatalf("missing expected generated file %s", name)
		}
	}
	if !strings.Contains(snap["test_generated_stat_linux.go"], "syscall.Stat_t") {
		t.Fatal("linux wrapper missing syscall.Stat_t")
	}
	if !strings.Contains(snap["test_generated_stat_windows.go"], "syscall.Win32FileAttributeData") {
		t.Fatal("windows wrapper missing syscall.Win32FileAttributeData")
	}
	if !strings.Contains(snap["test_generated_mode_on.go"], "func Mode[V ~int](t check.T, vals ...V)") {
		t.Fatal("feature wrapper missing generic variadic signature")
	}
	if !strings.Contains(snap["test_generated_mode_off.go"], "func Mode(t check.T, s string)") {
		t.Fatal("!feature wrapper missing string signature")
	}

	// Determinism across GOOS/tags.
	for _, env := range []struct{ os, arch, flags string }{
		{"linux", "amd64", "-tags=feature"},
		{"windows", "amd64", ""},
		{"darwin", "arm64", "-tags=feature"},
	} {
		t.Setenv("GOOS", env.os)
		t.Setenv("GOARCH", env.arch)
		t.Setenv("GOFLAGS", env.flags)
		if err := runLint(nil); err != nil {
			t.Fatalf("lint (%s %s): %v", env.os, env.flags, err)
		}
		if err := runGenerate(nil); err != nil {
			t.Fatalf("generate (%s %s): %v", env.os, env.flags, err)
		}
		if !maps.Equal(snapshotGenerated(t, dir), snap) {
			t.Fatalf("output flipped under %s %s", env.os, env.flags)
		}
	}

	// Real cross-target consumer package calling platform- and tag-specific assertions.
	if err := os.Mkdir(filepath.Join(dir, "consumer"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "consumer/stat_linux.go"), `package consumer
import (
	"syscall"
	"example.com/app/internal/testy/assert"
	"example.com/app/internal/testy/check"
)
func CheckStat(t check.T, st syscall.Stat_t) { assert.Stat(t, st) }
`)
	writeFile(t, filepath.Join(dir, "consumer/stat_windows.go"), `package consumer
import (
	"syscall"
	"example.com/app/internal/testy/assert"
	"example.com/app/internal/testy/check"
)
func CheckStat(t check.T, attr syscall.Win32FileAttributeData) { assert.Stat(t, attr, "ok") }
`)
	writeFile(t, filepath.Join(dir, "consumer/mode_on.go"), `//go:build feature

package consumer
import (
	"example.com/app/internal/testy/assert"
	"example.com/app/internal/testy/check"
)
func CheckMode(t check.T) { assert.Mode(t, 1, 2) }
`)
	writeFile(t, filepath.Join(dir, "consumer/mode_off.go"), `//go:build !feature

package consumer
import (
	"example.com/app/internal/testy/assert"
	"example.com/app/internal/testy/check"
)
func CheckMode(t check.T) { assert.Mode(t, "off") }
`)

	for _, goos := range []string{"linux", "windows", "darwin"} {
		for _, tags := range []string{"", "feature"} {
			crossBuildPkg(t, dir, "./consumer", goos, "amd64", "0", tags)
		}
	}

	// Handwritten override for ONLY the linux declaration removes only the linux generated file.
	writeFile(t, filepath.Join(dir, "assert/stat_linux.go"), `package assert
import (
	"syscall"
	"example.com/app/internal/testy/check"
)
func Stat(t check.T, st syscall.Stat_t) {
	t.Helper()
	if !check.Stat(t, st) {
		t.FailNow()
	}
}
`)
	if err := runGenerate(nil); err != nil {
		t.Fatalf("partial handwritten override generate: %v", err)
	}
	after := snapshotGenerated(t, dir)
	if len(after) != 3 || after["test_generated_stat_linux.go"] != "" || after["test_generated_stat_windows.go"] == "" {
		t.Fatalf("expected only linux generated file removed, got %v", after)
	}
	if err := runLint(nil); err != nil {
		t.Fatalf("lint after partial override: %v", err)
	}
	crossBuildPkg(t, dir, "./consumer", "linux", "amd64", "0", "")
	crossBuildPkg(t, dir, "./consumer", "windows", "amd64", "0", "")
}

func TestPairConstrainedFileSafety(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("CGO_ENABLED", "0")
	dir := pairModule(t, "internal/testy")
	writeFile(t, filepath.Join(dir, "check/common.go"), `package check
type T interface { Helper(); FailNow() }
func Always(t T) bool { return true }
`)
	writeFile(t, filepath.Join(dir, "check/only_linux.go"), `package check
func Linux(t T) bool { return true }
`)
	const hand = "package assert\nfunc Custom() {}\n"
	writeFile(t, filepath.Join(dir, "assert/custom.go"), hand)
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}

	uncondPath := filepath.Join(dir, "assert/test_generated_common.go")
	linuxPath := filepath.Join(dir, "assert/test_generated_only_linux.go")
	uncondOrig := readFile(t, uncondPath)
	linuxOrig := readFile(t, linuxPath)

	// 1. Local edit to constrained generated file blocks both lint and generate
	//    without touching unconditional output or the edited file.
	edited := linuxOrig + "// local edit\n"
	writeFile(t, linuxPath, edited)
	writeFile(t, filepath.Join(dir, "check/common.go"), `package check
type T interface { Helper(); FailNow() }
func Always(t T) bool { return true }
func Added(t T) bool { return true }
`)
	for _, command := range []string{"lint", "generate"} {
		if err := runPairs(command, nil); err == nil || !strings.Contains(err.Error(), "edited") {
			t.Fatalf("%s: expected edited refusal, got %v", command, err)
		}
		if readFile(t, uncondPath) != uncondOrig || readFile(t, linuxPath) != edited {
			t.Fatalf("%s modified files despite edit conflict", command)
		}
	}
	writeFile(t, linuxPath, linuxOrig)
	writeFile(t, filepath.Join(dir, "check/common.go"), `package check
type T interface { Helper(); FailNow() }
func Always(t T) bool { return true }
`)

	// 2. Unstamped file in reserved assert/test_generated_*.go namespace is rejected and never deleted.
	unstamped := filepath.Join(dir, "assert/test_generated_mine.go")
	writeFile(t, unstamped, "package assert\nfunc Mine() {}\n")
	for _, command := range []string{"lint", "generate"} {
		if err := runPairs(command, nil); err == nil || !strings.Contains(err.Error(), "not generated by testy generate") {
			t.Fatalf("%s: expected unstamped refusal, got %v", command, err)
		}
		if readFile(t, unstamped) != "package assert\nfunc Mine() {}\n" {
			t.Fatalf("%s modified unstamped file", command)
		}
	}
	if err := os.Remove(unstamped); err != nil {
		t.Fatal(err)
	}

	// 3. Stale stamped legacy assert/test_generated.go is detected by lint and removed by generate.
	legacyBody := []byte("package assert\n")
	legacyPath := filepath.Join(dir, "assert", pairFile)
	writeFile(t, legacyPath, pairHeader+generatedStamp(legacyBody)+"\n\n"+string(legacyBody))
	if err := runLint(nil); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale legacy %s, got %v", pairFile, err)
	}
	if err := runGenerate(nil); err != nil {
		t.Fatalf("legacy cleanup failed: %v", err)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("stale legacy %s was not removed", pairFile)
	}

	// 4. Hard link to constrained generated file must not be clobbered on regeneration.
	hardlink := filepath.Join(t.TempDir(), "saved_linux.go")
	if err := os.Link(linuxPath, hardlink); err == nil {
		writeFile(t, filepath.Join(dir, "check/only_linux.go"), `package check
func Linux(t T) bool { return true }
func LinuxTwo(t T) bool { return false }
`)
		if err := runGenerate(nil); err != nil {
			t.Fatal(err)
		}
		if readFile(t, hardlink) != linuxOrig || !strings.Contains(readFile(t, linuxPath), "func LinuxTwo(") {
			t.Fatal("regeneration clobbered hard link to constrained generated file")
		}
		linuxOrig = readFile(t, linuxPath)
	}

	// 5. Symlink at constrained generated file is refused.
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.Rename(linuxPath, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, linuxPath); err == nil {
		for _, command := range []string{"lint", "generate"} {
			if err := runPairs(command, nil); err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("%s: expected symlink refusal, got %v", command, err)
			}
			if readFile(t, outside) != linuxOrig {
				t.Fatalf("%s modified symlink target", command)
			}
		}
		if err := os.Remove(linuxPath); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(outside, linuxPath); err != nil {
		t.Fatal(err)
	}

	// 6. Changing constraint cleans ONLY owned obsolete output, keeping handwritten assert/custom.go.
	if err := os.Remove(filepath.Join(dir, "check/only_linux.go")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "check/only_linux_amd64.go"), `package check
func Linux(t T) bool { return true }
`)
	if err := runLint(nil); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale error on constraint change, got %v", err)
	}
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(linuxPath); !os.IsNotExist(err) {
		t.Fatal("obsolete constrained generated file was not removed")
	}
	newPath := filepath.Join(dir, "assert/test_generated_only_linux_amd64.go")
	if !strings.Contains(readFile(t, newPath), "func Linux(t check.T)") {
		t.Fatal("missing new constrained generated file")
	}
	if readFile(t, filepath.Join(dir, "assert/custom.go")) != hand {
		t.Fatal("handwritten assert/custom.go was modified")
	}
	if err := runLint(nil); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateRejectsNonCheckPredicate(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir := pairModule(t, "internal/testy")
	writeFile(t, filepath.Join(dir, "check/check.go"), `package check
func IsRetryable(err error) bool { return err != nil }
`)
	writeFile(t, filepath.Join(dir, "assert/assert.go"), "package assert\n")
	for _, command := range []string{"generate", "lint"} {
		err := runPairs(command, nil)
		if err == nil || !strings.Contains(err.Error(), "check.IsRetryable") || !strings.Contains(err.Error(), "Helper()") {
			t.Fatalf("%s: expected targeted diagnostic for non-check predicate, got %v", command, err)
		}
	}
}
