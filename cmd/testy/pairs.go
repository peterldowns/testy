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
	"slices"
	"strings"
)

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
	assertRel := path.Join(dest, "assert")
	if err := checkSyncDir(root, assertRel); err != nil {
		return err
	}
	existing, err := readExistingGenerated(root, assertRel)
	if err != nil {
		return err
	}
	p, err := loadPairs(dir, path.Join(module, dest))
	if err != nil {
		return err
	}
	want, err := p.wrappers()
	if err != nil {
		return err
	}
	toWrite, toRemove := diffGenerated(existing, want)
	if len(toWrite) == 0 && len(toRemove) == 0 {
		return nil
	}
	if command == "lint" {
		return p.formatLintError(dest, assertRel, existing, toWrite, toRemove)
	}
	// Preflight every write target before mutating disk.
	for _, name := range toWrite {
		if _, err := readGenerated(root, path.Join(assertRel, name)); err != nil {
			return err
		}
	}
	assertDir := filepath.Join(root, filepath.FromSlash(assertRel))
	for _, name := range toWrite {
		if err := writeSyncFile(filepath.Join(assertDir, name), want[name]); err != nil {
			return err
		}
	}
	for _, name := range toRemove {
		if err := os.Remove(filepath.Join(assertDir, name)); err != nil {
			return err
		}
	}
	return nil
}

func readExistingGenerated(root, assertRel string) (map[string][]byte, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(assertRel)))
	if err != nil {
		return nil, err
	}
	existing := make(map[string][]byte)
	for _, entry := range entries {
		name := entry.Name()
		if !isGeneratedPairFile(name) {
			continue
		}
		data, err := readGenerated(root, path.Join(assertRel, name))
		if err != nil {
			return nil, err
		}
		existing[name] = data
	}
	return existing, nil
}

func diffGenerated(existing, want map[string][]byte) (toWrite, toRemove []string) {
	for name, body := range want {
		if !bytes.Equal(existing[name], body) {
			toWrite = append(toWrite, name)
		}
	}
	for name := range existing {
		if _, keep := want[name]; !keep {
			toRemove = append(toRemove, name)
		}
	}
	slices.Sort(toWrite)
	slices.Sort(toRemove)
	return toWrite, toRemove
}

func (p *pairs) formatLintError(dest, assertRel string, existing map[string][]byte, toWrite, toRemove []string) error {
	plannedByName := make(map[string][]*ast.FuncDecl, len(p.planned))
	for _, pf := range p.planned {
		plannedByName[pf.outName] = pf.funcs
	}
	var missing, stale []string
	for _, name := range toWrite {
		old := existing[name]
		if old != nil {
			stale = append(stale, path.Join(assertRel, name))
		}
		for _, fn := range plannedByName[name] {
			fnName := fn.Name.Name
			if old == nil || (!bytes.Contains(old, []byte("\nfunc "+fnName+"(")) && !bytes.Contains(old, []byte("\nfunc "+fnName+"["))) {
				missing = append(missing, "assert."+fnName)
			}
		}
	}
	for _, name := range toRemove {
		stale = append(stale, path.Join(assertRel, name))
	}
	slices.Sort(stale)
	switch {
	case len(missing) > 0 && len(stale) > 0:
		return fmt.Errorf("missing %s and stale %s; run testy generate %s", strings.Join(missing, ", "), strings.Join(stale, ", "), dest)
	case len(missing) > 0:
		return fmt.Errorf("missing %s; run testy generate %s", strings.Join(missing, ", "), dest)
	default:
		return fmt.Errorf("%s is stale; run testy generate %s", strings.Join(stale, ", "), dest)
	}
}

type pairs struct {
	dir            string
	fileset        *token.FileSet
	exports        map[string]string
	imports        types.Importer
	checkPath      string
	assertPath     string
	assertFiles    []*ast.File
	assertDeclared map[string]bool
	assertNames    map[string]bool
	handwritten    map[string]map[string]bool // func name -> set of canonicalBuild keys
	checkDecls     map[string]bool
	checks         []*types.Func
	activeChecks   map[string]*types.Func
	planned        []plannedFile
}

type plannedFile struct {
	outName   string
	extraTags []string
	source    pairSource
	funcs     []*ast.FuncDecl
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
// and build tags. The old generated files may no longer compile (e.g. a check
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
	p := &pairs{
		dir:            dir,
		fileset:        token.NewFileSet(),
		exports:        make(map[string]string),
		checkPath:      base + "/check",
		assertPath:     base + "/assert",
		assertDeclared: make(map[string]bool),
		assertNames:    make(map[string]bool),
		handwritten:    make(map[string]map[string]bool),
		checkDecls:     make(map[string]bool),
		activeChecks:   make(map[string]*types.Func),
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
		case p.checkPath:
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
	if err := p.loadChecks(checkPkg); err != nil {
		return nil, err
	}
	if err := p.loadPairSources(dir, checkPkg, assertPkg); err != nil {
		return nil, err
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

func (p *pairs) loadChecks(checkPkg pairPackage) error {
	if checkPkg.Error != nil {
		// A package consisting entirely of constrained files may have no active
		// declarations on this target.
		if len(checkPkg.IgnoredGoFiles) != 0 && strings.Contains(checkPkg.Error.Err, "build constraints exclude all Go files") {
			return nil
		}
		return fmt.Errorf("loading check: %s", checkPkg.Error.Err)
	}
	check, err := p.imports.Import(p.checkPath)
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
		p.activeChecks[fn.Name()] = fn
	}
	return nil
}

// Render all per-source wrapper files and type-check the proposed active assert
// package before writing anything. This catches unnameable types, missing
// Helper/FailNow methods, redeclarations, and handwritten signature mismatches
// for the current build target.
func (p *pairs) wrappers() (map[string][]byte, error) {
	want := make(map[string][]byte, len(p.planned))
	seen := make(map[string]string, len(p.planned))
	files := slices.Clone(p.assertFiles)

	for _, pf := range p.planned {
		key := strings.ToLower(pf.outName)
		if other, ok := seen[key]; ok {
			return nil, fmt.Errorf("conflicting generated paths %q and %q", other, pf.outName)
		}
		if p.assertNames[key] {
			return nil, fmt.Errorf("generated path %q conflicts with an existing assert file", pf.outName)
		}
		seen[key] = pf.outName

		src, err := p.renderFileWrappers(pf)
		if err != nil {
			return nil, err
		}
		filename := filepath.Join(p.dir, "assert", pf.outName)
		parsed, err := parser.ParseFile(p.fileset, filename, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		if pf.source.active {
			files = append(files, parsed)
		}
		want[pf.outName] = src
	}

	if len(files) == 0 && len(p.checks) == 0 {
		return want, nil
	}
	cfg := types.Config{Importer: p.imports}
	assertPkg, err := cfg.Check(p.assertPath, p.fileset, files, nil)
	if err != nil {
		return nil, err
	}
	for _, check := range p.checks {
		fn, ok := assertPkg.Scope().Lookup(check.Name()).(*types.Func)
		if !ok || !matchingSignatures(check.Type().(*types.Signature), fn.Type().(*types.Signature)) {
			return nil, fmt.Errorf("assert.%s must match check.%s's parameters and type constraints and return nothing", check.Name(), check.Name())
		}
	}
	return want, nil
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
