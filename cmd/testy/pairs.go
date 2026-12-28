package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

const pairFile = "test_generated.go"

func runLint(args []string) error {
	return runPairs("lint", args)
}

func runGenerate(args []string) error {
	return runPairs("generate", args)
}

func runPairs(command string, args []string) error {
	dest := "internal/testy"
	switch len(args) {
	case 0:
	case 1:
		dest = args[0]
	default:
		return fmt.Errorf("%s accepts at most one destination argument", command)
	}
	if dest != "." {
		cleaned, err := cleanDest(dest)
		if err != nil {
			return err
		}
		dest = cleaned
	}
	root, module, err := resolveModule()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, filepath.FromSlash(dest))
	rel := path.Join(dest, "assert", pairFile)
	filename := filepath.Join(root, filepath.FromSlash(rel))
	old, err := readGenerated(root, rel)
	if err != nil {
		return err
	}
	p, err := loadPairs(dir, path.Join(module, dest))
	if err != nil {
		return err
	}
	want, err := p.wrappers(filename)
	if err != nil {
		return err
	}
	if bytes.Equal(old, want) {
		return nil
	}
	if command == "lint" {
		var missing []string
		for _, fn := range p.missing {
			missing = append(missing, "assert."+fn.Name())
		}
		if old == nil {
			return fmt.Errorf("missing %s; run testy generate %s", strings.Join(missing, ", "), dest)
		}
		return fmt.Errorf("%s is stale; run testy generate %s", filename, dest)
	}
	if want == nil {
		return os.Remove(filename)
	}
	return writeSyncFile(filename, want)
}

type pairs struct {
	dir        string
	fileset    *token.FileSet
	exports    map[string]string
	imports    types.Importer
	assertPath string
	files      []*ast.File
	declared   map[string]bool
	checks     []*types.Func
	missing    []*types.Func
}

type pairPackage struct {
	ImportPath     string
	Export         string
	GoFiles        []string
	CgoFiles       []string
	IgnoredGoFiles []string
	Error          *struct{ Err string }
}

// Ask Go for the active files and export data, including module replacements
// and build tags. The old generated file may no longer compile (e.g. a check
// was deleted), so only import check and rebuild assert from source below.
func loadPairs(dir, base string) (*pairs, error) {
	cmd := exec.Command("go", "list", "-e", "-deps", "-export", "-json=ImportPath,Export,GoFiles,CgoFiles,IgnoredGoFiles,Error", "./check", "./assert")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("go list: %w: %s", err, exit.Stderr)
		}
		return nil, err
	}
	checkPath := base + "/check"
	p := &pairs{
		dir:        dir,
		fileset:    token.NewFileSet(),
		exports:    make(map[string]string),
		assertPath: base + "/assert",
		declared:   make(map[string]bool),
	}
	var checkPkg, assertPkg pairPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var pkg pairPackage
		if err := dec.Decode(&pkg); err != nil {
			return nil, err
		}
		p.exports[pkg.ImportPath] = pkg.Export
		switch pkg.ImportPath {
		case checkPath:
			checkPkg = pkg
		case p.assertPath:
			assertPkg = pkg
		}
	}
	p.imports = importer.ForCompiler(p.fileset, "gc", func(name string) (io.ReadCloser, error) {
		if p.exports[name] == "" {
			return nil, fmt.Errorf("no export data for %s; check that its dependencies are installed", name)
		}
		return os.Open(p.exports[name])
	})
	if err := p.loadChecks(checkPath, checkPkg); err != nil {
		return nil, err
	}
	if err := p.loadPairSources(dir, checkPkg, assertPkg); err != nil {
		return nil, err
	}
	for _, fn := range p.checks {
		if !p.declared[fn.Name()] {
			p.missing = append(p.missing, fn)
		}
	}
	return p, nil
}

func (p *pairs) importPackage(importPath string) (*types.Package, error) {
	if p.exports[importPath] == "" {
		cmd := exec.Command("go", "list", "-e", "-deps", "-export", "-json=ImportPath,Export", importPath)
		cmd.Env = append(os.Environ(), "GOWORK=off")
		cmd.Dir = p.dir
		out, err := cmd.Output()
		if err != nil {
			return nil, err
		}
		dec := json.NewDecoder(bytes.NewReader(out))
		for dec.More() {
			var pkg pairPackage
			if err := dec.Decode(&pkg); err != nil {
				return nil, err
			}
			if pkg.Export != "" {
				p.exports[pkg.ImportPath] = pkg.Export
			}
		}
	}
	return p.imports.Import(importPath)
}

func (p *pairs) loadChecks(checkPath string, checkPkg pairPackage) error {
	if checkPkg.Error != nil {
		// A package consisting entirely of constrained handwritten pairs
		// may have no active declarations on this target.
		if len(checkPkg.IgnoredGoFiles) != 0 && strings.Contains(checkPkg.Error.Err, "build constraints exclude all Go files") {
			return nil
		}
		return fmt.Errorf("loading check: %s", checkPkg.Error.Err)
	}
	check, err := p.imports.Import(checkPath)
	if err != nil {
		return err
	}
	for _, name := range check.Scope().Names() {
		fn, ok := check.Scope().Lookup(name).(*types.Func)
		if !ok || !fn.Exported() {
			continue
		}
		results := fn.Type().(*types.Signature).Results()
		if results.Len() != 1 || !types.Identical(results.At(0).Type(), types.Typ[types.Bool]) {
			continue
		}
		p.checks = append(p.checks, fn)
	}
	return nil
}

// Validate the proposed package, not the on-disk one. This also catches
// unnameable types and missing Helper/FailNow methods before writing anything.
func (p *pairs) wrappers(filename string) ([]byte, error) {
	files := p.files
	var src []byte
	if len(p.missing) != 0 {
		var err error
		src, err = renderWrappers(p.missing, p.declared)
		if err != nil {
			return nil, err
		}
		file, err := parser.ParseFile(p.fileset, filename, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	cfg := types.Config{Importer: p.imports}
	assert, err := cfg.Check(p.assertPath, p.fileset, files, nil)
	if err != nil {
		return nil, err
	}
	for _, check := range p.checks {
		fn, ok := assert.Scope().Lookup(check.Name()).(*types.Func)
		if !ok || !matchingSignatures(check.Type().(*types.Signature), fn.Type().(*types.Signature)) {
			return nil, fmt.Errorf("assert.%s must match check.%s's parameters and type constraints and return nothing", check.Name(), check.Name())
		}
	}
	return src, nil
}

func matchingSignatures(check, assert *types.Signature) bool {
	if assert.Results().Len() != 0 || check.Variadic() != assert.Variadic() || check.TypeParams().Len() != assert.TypeParams().Len() {
		return false
	}
	if check.TypeParams().Len() != 0 {
		// Substitute by position so parameter names don't matter. Validate both
		// directions: a stricter or a looser constraint is a mismatch.
		instantiate := func(sig, other *types.Signature) (*types.Signature, error) {
			args := make([]types.Type, other.TypeParams().Len())
			for i := range args {
				args[i] = other.TypeParams().At(i)
			}
			inst, err := types.Instantiate(nil, sig, args, true)
			if err != nil {
				return nil, err
			}
			return inst.(*types.Signature), nil
		}
		if _, err := instantiate(check, assert); err != nil {
			return false
		}
		inst, err := instantiate(assert, check)
		if err != nil {
			return false
		}
		assert = inst
	}
	return types.Identical(check.Params(), assert.Params())
}
