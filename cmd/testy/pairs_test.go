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
