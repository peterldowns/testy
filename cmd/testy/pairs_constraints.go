package main

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

type pairSource struct {
	*ast.File
	build  string
	active bool
}

// Generated assertions are unconditional. Check both sides of each pair, even
// in files excluded from this build, before replacing or removing any output.
func (p *pairs) loadPairSources(dir string, checkPkg, assertPkg pairPackage) error {
	asserts, err := p.pairSources(dir, "assert", assertPkg)
	if err != nil {
		return err
	}
	constrained := make(map[string][]string)
	for _, file := range asserts {
		if file.active {
			p.files = append(p.files, file.File)
		}
		for name, obj := range file.Scope.Objects {
			if file.active {
				p.declared[name] = true
			}
			if file.build != "" && obj.Kind == ast.Fun {
				constrained[name] = append(constrained[name], file.build)
			}
		}
	}

	checks, err := p.pairSources(dir, "check", checkPkg)
	if err != nil {
		return err
	}
	active := make(map[string]bool, len(p.checks))
	for _, fn := range p.checks {
		active[fn.Name()] = true
	}
	aliases := make(map[string]ast.Expr)
	for _, file := range checks {
		for name, obj := range file.Scope.Objects {
			if spec, ok := obj.Decl.(*ast.TypeSpec); ok && spec.Assign.IsValid() {
				aliases[name] = spec.Type
			}
		}
	}
	for _, file := range checks {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() {
				continue
			}
			name := fn.Name.Name
			if file.active && !active[name] || !file.active && !boolResult(fn.Type.Results, aliases) {
				continue
			}
			if file.build == "" {
				if len(constrained[name]) != 0 {
					return fmt.Errorf("check.%s is unconditional: remove the build constraints from handwritten assert.%s", name, name)
				}
				continue
			}
			if slices.Contains(constrained[name], file.build) {
				continue
			}
			return fmt.Errorf("cannot generate an unconditional assert.%s for check.%s: write a handwritten assert.%s with matching build constraints", name, name, name)
		}
	}
	return nil
}

// Excluded files have no export data. Follow package-local aliases without
// trying to type-check mutually exclusive files as a single package.
func boolResult(results *ast.FieldList, aliases map[string]ast.Expr) bool {
	if results.NumFields() != 1 {
		return false
	}
	result := results.List[0].Type
	for remaining := len(aliases); remaining >= 0; {
		switch expr := result.(type) {
		case *ast.ParenExpr:
			result = expr.X
		case *ast.Ident:
			if expr.Name == "bool" {
				return true
			}
			result = aliases[expr.Name]
			remaining--
		default:
			return false
		}
	}
	return false
}

func (p *pairs) pairSources(dir, sub string, pkg pairPackage) ([]pairSource, error) {
	var sources []pairSource
	for _, group := range []struct {
		names  []string
		active bool
	}{{pkg.GoFiles, true}, {pkg.CgoFiles, true}, {pkg.IgnoredGoFiles, false}} {
		for _, name := range group.names {
			if sub == "assert" && name == pairFile || strings.HasSuffix(name, "_test.go") {
				continue
			}
			filename := filepath.Join(dir, sub, name)
			file, err := parser.ParseFile(p.fileset, filename, nil, parser.ParseComments)
			if err != nil {
				return nil, err
			}
			if !group.active && file.Name.Name != sub {
				continue // e.g. a build-ignored generator in package main
			}
			condition, err := pairBuild(name, file)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", filename, err)
			}
			sources = append(sources, pairSource{file, condition, group.active})
		}
	}
	return sources, nil
}

func pairBuild(name string, file *ast.File) (string, error) {
	// Ask go/build which suffixes restrict this file. An empty target matches
	// none of them; adding each suffix as a tag also handles _GOOS_GOARCH.
	// Supply a package-only header so explicit constraints don't interfere.
	ctx := build.Context{OpenFile: func(string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("package p")), nil
	}}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.TrimSuffix(stem, "_test")
	for i := strings.LastIndexByte(stem, '_'); i > 0; i = strings.LastIndexByte(stem, '_') {
		match, err := ctx.MatchFile("", name)
		if err != nil {
			return "", err
		}
		if match {
			break
		}
		ctx.BuildTags = append(ctx.BuildTags, stem[i+1:])
		stem = stem[:i]
	}
	terms := ctx.BuildTags
	for _, imp := range file.Imports {
		if imp.Path.Value == `"C"` {
			terms = append(terms, "cgo")
		}
	}
	implicit := len(terms)
	for _, group := range file.Comments {
		if group.Pos() >= file.Package {
			break
		}
		for _, comment := range group.List {
			line := comment.Text
			modern := constraint.IsGoBuild(line)
			if !modern && (group == file.Doc || !constraint.IsPlusBuild(line)) {
				continue
			}
			expr, err := constraint.Parse(line)
			if err != nil {
				return "", err
			}
			if modern { // //go:build takes precedence over // +build.
				terms = appendBuildTerms(terms[:implicit], expr)
				return buildKey(terms), nil
			}
			terms = appendBuildTerms(terms, expr)
		}
	}
	return buildKey(terms), nil
}

func appendBuildTerms(terms []string, expr constraint.Expr) []string {
	if and, ok := expr.(*constraint.AndExpr); ok {
		return appendBuildTerms(appendBuildTerms(terms, and.X), and.Y)
	}
	return append(terms, expr.String())
}

func buildKey(terms []string) string {
	slices.Sort(terms)
	return strings.Join(slices.Compact(terms), ",")
}
