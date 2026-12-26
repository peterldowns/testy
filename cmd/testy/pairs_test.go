package main

import (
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
	generated := filepath.Join(dir, "assert", pairFile)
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
	name := filepath.Join(dir, "assert", pairFile)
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
	output := filepath.Join(dir, "assert", pairFile)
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
	for _, rel := range []string{"internal", "internal/testy", "internal/testy/assert", "internal/testy/assert/" + pairFile} {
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
			output := filepath.Join(dir, "assert", pairFile)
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
	for _, tc := range []struct{ name, header, assertHeader string }{
		{"custom_linux.go", "", "//go:build linux\n\n"},
		{"custom_amd64.go", "", "//go:build amd64\n\n"},
		{"custom_linux_amd64.go", "", "//go:build linux && amd64\n\n"},
		{"custom.go", "//go:build feature\n\n", "//go:build feature\n\n"},
		{"legacy.go", "// +build feature\n\n", "//go:build feature\n\n"},
		{"reordered_or.go", "//go:build linux || darwin\n\n", "//go:build darwin || linux\n\n"},
		{"distributed.go", "//go:build (linux || darwin) && amd64\n\n", "//go:build (amd64 && darwin) || (amd64 && linux)\n\n"},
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
			output := filepath.Join(dir, "assert", pairFile)
			before := readFile(t, output)
			writeFile(t, common, base)
			writeFile(t, filepath.Join(dir, "check", tc.name), tc.header+"package check\nfunc Optional(t T) Flag { return true }\n")
			builds := []struct{ os, arch, flags string }{
				{"linux", "amd64", "-tags=feature"},
				{"windows", "arm64", ""},
			}
			for _, target := range builds {
				t.Setenv("GOOS", target.os)
				t.Setenv("GOARCH", target.arch)
				t.Setenv("GOFLAGS", target.flags)
				requirePairBuildError(t, "Optional")
				if readFile(t, output) != before {
					t.Fatalf("%s: modified stale output despite an unmatched check", target.os)
				}
			}
			writeFile(t, filepath.Join(dir, "assert/handwritten.go"), tc.assertHeader+`package assert
import "example.com/app/internal/testy/check"
func Optional(t check.T) { if !check.Optional(t) { t.FailNow() } }
`)
			for _, target := range builds {
				t.Setenv("GOOS", target.os)
				t.Setenv("GOARCH", target.arch)
				t.Setenv("GOFLAGS", target.flags)
				if err := runGenerate(nil); err != nil {
					t.Fatalf("%s: %v", target.os, err)
				}
				if err := runLint(nil); err != nil {
					t.Fatalf("%s: %v", target.os, err)
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("%s: expected only the handwritten pair, got %v", target.os, err)
				}
			}
		})
	}
}

func TestPairConstrainedAssertion(t *testing.T) {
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
	for _, target := range []string{"linux", "windows"} {
		t.Setenv("GOOS", target)
		t.Setenv("GOARCH", "amd64")
		requirePairBuildError(t, "Always")
		if _, err := os.Stat(filepath.Join(dir, "assert", pairFile)); !os.IsNotExist(err) {
			t.Fatalf("%s: unexpectedly generated an unconditional assertion", target)
		}
	}
}

func TestPairOnlyConstrainedFiles(t *testing.T) {
	t.Setenv("GOOS", "windows")
	t.Setenv("GOARCH", "amd64")
	dir := pairModule(t, "internal/testy")
	writeFile(t, filepath.Join(dir, "check/check_linux.go"), `package check
func Platform(n int) bool { return n > 0 }
func Other() string { return "" }
`)
	requirePairBuildError(t, "Platform")
	writeFile(t, filepath.Join(dir, "assert/assert_linux.go"), "package assert\nfunc Platform(n int) {}\n")
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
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
type NotBool int
type NamedBool bool
`)
	if err := os.Mkdir(filepath.Join(dir, "linuxonly"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "linuxonly/linuxonly_linux.go"), `package linuxonly
type Flag = bool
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
	output := filepath.Join(dir, "assert", pairFile)
	before := readFile(t, output)

	writeFile(t, filepath.Join(dir, "check/unix.go"), `//go:build linux || darwin

package check

import (
	"example.com/app/internal/testy/flags"
	"example.com/app/internal/testy/linuxonly"
	"example.com/app/internal/testy/mixed"
	mf "example.com/app/internal/testy/mixed"
)

func Imported(t T) flags.Flag { return true }
func TargetOnly(t T) linuxonly.Flag { return true }
func Mixed(t T) mixed.Flag { return true }
func MixedAliased(t T) mf.Flag { return true }
func HelperInt() flags.NotBool { return 0 }
func HelperNamed() flags.NamedBool { return false }
func HelperMixed() mixed.Other { return 0 }
`)
	writeFile(t, filepath.Join(dir, "check/unix_dot.go"), `//go:build linux || darwin

package check

import (
	. "example.com/app/internal/testy/mixed"
	. "example.com/app/internal/testy/flags"
)

func DotHelper() NotBool { return 0 }
`)
	t.Setenv("GOOS", "windows")
	t.Setenv("GOARCH", "amd64")
	t.Setenv("GOFLAGS", "")
	requirePairBuildError(t, "Imported")
	if readFile(t, output) != before {
		t.Fatal("modified generated output despite unmatched inactive imported bool alias")
	}

	writeFile(t, filepath.Join(dir, "assert/unix.go"), `//go:build darwin || linux

package assert

import "example.com/app/internal/testy/check"

func Imported(t check.T) {
	t.Helper()
	if !check.Imported(t) {
		t.FailNow()
	}
}
`)
	requirePairBuildError(t, "TargetOnly")

	writeFile(t, filepath.Join(dir, "assert/unix.go"), `//go:build darwin || linux

package assert

import "example.com/app/internal/testy/check"

func Imported(t check.T) {
	t.Helper()
	if !check.Imported(t) {
		t.FailNow()
	}
}

func TargetOnly(t check.T) {
	t.Helper()
	if !check.TargetOnly(t) {
		t.FailNow()
	}
}
`)
	requirePairBuildError(t, "Mixed")

	writeFile(t, filepath.Join(dir, "assert/unix.go"), `//go:build darwin || linux

package assert

import "example.com/app/internal/testy/check"

func Imported(t check.T) {
	t.Helper()
	if !check.Imported(t) {
		t.FailNow()
	}
}

func TargetOnly(t check.T) {
	t.Helper()
	if !check.TargetOnly(t) {
		t.FailNow()
	}
}

func Mixed(t check.T) {
	t.Helper()
	if !check.Mixed(t) {
		t.FailNow()
	}
}
`)
	requirePairBuildError(t, "MixedAliased")

	writeFile(t, filepath.Join(dir, "assert/unix.go"), `//go:build darwin || linux

package assert

import "example.com/app/internal/testy/check"

func Imported(t check.T) {
	t.Helper()
	if !check.Imported(t) {
		t.FailNow()
	}
}

func TargetOnly(t check.T) {
	t.Helper()
	if !check.TargetOnly(t) {
		t.FailNow()
	}
}

func Mixed(t check.T) {
	t.Helper()
	if !check.Mixed(t) {
		t.FailNow()
	}
}

func MixedAliased(t check.T) {
	t.Helper()
	if !check.MixedAliased(t) {
		t.FailNow()
	}
}
`)
	if err := runGenerate(nil); err != nil {
		t.Fatal(err)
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

func requirePairBuildError(t *testing.T, name string) {
	t.Helper()
	for _, command := range []string{"generate", "lint"} {
		err := runPairs(command, nil)
		if err == nil || !strings.Contains(err.Error(), "assert."+name) || !strings.Contains(err.Error(), "handwritten") || !strings.Contains(err.Error(), "build constraint") {
			t.Fatalf("%s: expected guidance for a build-constrained pair, got %v", command, err)
		}
	}
}
