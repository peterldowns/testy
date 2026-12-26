package main

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/types"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type pairSource struct {
	*ast.File
	build  constraint.Expr
	active bool
}

type checkAlias struct {
	file *ast.File
	expr ast.Expr
}

// Generated assertions are unconditional. Check both sides of each pair, even
// in files excluded from this build, before replacing or removing any output.
func (p *pairs) loadPairSources(dir string, checkPkg, assertPkg pairPackage) error {
	asserts, err := p.pairSources(dir, "assert", assertPkg)
	if err != nil {
		return err
	}
	unconditionalAsserts := make(map[string]bool)
	constrainedAsserts := make(map[string]constraint.Expr)
	for _, file := range asserts {
		if file.active {
			p.files = append(p.files, file.File)
		}
		for name, obj := range file.Scope.Objects {
			if file.active {
				p.declared[name] = true
			}
			if obj.Kind != ast.Fun {
				continue
			}
			if file.build == nil {
				unconditionalAsserts[name] = true
			} else {
				constrainedAsserts[name] = orBuild(constrainedAsserts[name], file.build)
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
	aliases := make(map[string][]checkAlias)
	definedTypes := make(map[string]bool)
	for _, file := range checks {
		for name, obj := range file.Scope.Objects {
			if spec, ok := obj.Decl.(*ast.TypeSpec); ok {
				if spec.Assign.IsValid() {
					aliases[name] = append(aliases[name], checkAlias{file: file.File, expr: spec.Type})
				} else {
					definedTypes[name] = true
				}
			}
		}
	}
	unconditionalChecks := make(map[string]bool)
	constrainedChecks := make(map[string]constraint.Expr)
	var constrainedNames []string
	for _, file := range checks {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() {
				continue
			}
			name := fn.Name.Name
			if file.active && !active[name] || !file.active && !p.boolResult(file.File, fn.Type.Results, aliases, definedTypes) {
				continue
			}
			if file.build == nil {
				unconditionalChecks[name] = true
				if constrainedAsserts[name] != nil {
					return fmt.Errorf("check.%s is unconditional: remove the build constraints from handwritten assert.%s", name, name)
				}
				continue
			}
			if constrainedChecks[name] == nil {
				constrainedNames = append(constrainedNames, name)
			}
			constrainedChecks[name] = orBuild(constrainedChecks[name], file.build)
		}
	}
	for _, name := range constrainedNames {
		if unconditionalChecks[name] {
			continue
		}
		if unconditionalAsserts[name] || !sameBuild(constrainedChecks[name], constrainedAsserts[name]) {
			return fmt.Errorf("cannot generate an unconditional assert.%s for check.%s: write a handwritten assert.%s with matching build constraints", name, name, name)
		}
	}
	return nil
}

// Excluded files have no export data. Follow package-local and imported bool
// aliases without trying to type-check mutually exclusive files as one package.
// When an imported type cannot be resolved under this build, treat it as a
// potential bool check so unsafe generation or silent skipping cannot happen.
func (p *pairs) boolResult(file *ast.File, results *ast.FieldList, aliases map[string][]checkAlias, definedTypes map[string]bool) bool {
	if results.NumFields() != 1 {
		return false
	}
	return p.isBoolExpr(file, results.List[0].Type, aliases, definedTypes, make(map[string]bool))
}

func (p *pairs) isBoolExpr(file *ast.File, expr ast.Expr, aliases map[string][]checkAlias, definedTypes map[string]bool, seen map[string]bool) bool {
	for {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			if e.Name == "bool" {
				return true
			}
			if defs := aliases[e.Name]; len(defs) != 0 {
				if seen[e.Name] {
					return false
				}
				seen[e.Name] = true
				for _, def := range defs {
					if p.isBoolExpr(def.file, def.expr, aliases, definedTypes, seen) {
						return true
					}
				}
				return false
			}
			if definedTypes[e.Name] || types.Universe.Lookup(e.Name) != nil {
				return false
			}
			return p.dotImportIsBool(file, e.Name)
		case *ast.SelectorExpr:
			pkgIdent, ok := e.X.(*ast.Ident)
			if !ok {
				return false
			}
			return p.importedTypeIsBool(file, pkgIdent.Name, e.Sel.Name)
		default:
			return false
		}
	}
}

func (p *pairs) dotImportIsBool(file *ast.File, typeName string) bool {
	unresolved := false
	for _, imp := range file.Imports {
		if imp.Name == nil || imp.Name.Name != "." {
			continue
		}
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		pkg, err := p.importPackage(importPath)
		if err != nil {
			unresolved = true
			continue
		}
		if isBool, found := pkgTypeIsBool(pkg, typeName); found {
			return isBool
		}
	}
	return unresolved
}

func (p *pairs) importedTypeIsBool(file *ast.File, pkgIdent, typeName string) bool {
	if pkgIdent == "C" {
		return false
	}
	var unaliased []string
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath == "C" {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == pkgIdent {
				pkg, err := p.importPackage(importPath)
				if err != nil {
					return true
				}
				isBool, found := pkgTypeIsBool(pkg, typeName)
				return !found || isBool
			}
			continue
		}
		if path.Base(importPath) == pkgIdent {
			unaliased = append([]string{importPath}, unaliased...)
		} else {
			unaliased = append(unaliased, importPath)
		}
	}
	unresolved := false
	for _, importPath := range unaliased {
		pkg, err := p.importPackage(importPath)
		if err != nil {
			unresolved = true
			continue
		}
		if pkg.Name() == pkgIdent {
			isBool, found := pkgTypeIsBool(pkg, typeName)
			return !found || isBool
		}
	}
	return unresolved
}

func pkgTypeIsBool(pkg *types.Package, typeName string) (isBool, found bool) {
	obj := pkg.Scope().Lookup(typeName)
	if obj == nil {
		return false, false
	}
	tn, ok := obj.(*types.TypeName)
	return ok && types.Identical(tn.Type(), types.Typ[types.Bool]), true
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

func pairBuild(name string, file *ast.File) (constraint.Expr, error) {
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
			return nil, err
		}
		if match {
			break
		}
		ctx.BuildTags = append(ctx.BuildTags, stem[i+1:])
		stem = stem[:i]
	}
	var implicit constraint.Expr
	for _, tag := range ctx.BuildTags {
		implicit = andBuild(implicit, &constraint.TagExpr{Tag: tag})
	}
	for _, imp := range file.Imports {
		if imp.Path.Value == `"C"` {
			implicit = andBuild(implicit, &constraint.TagExpr{Tag: "cgo"})
		}
	}
	var explicit constraint.Expr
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
				return nil, err
			}
			if modern { // //go:build takes precedence over // +build.
				return andBuild(implicit, expr), nil
			}
			explicit = andBuild(explicit, expr)
		}
	}
	return andBuild(implicit, explicit), nil
}

func andBuild(a, b constraint.Expr) constraint.Expr {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &constraint.AndExpr{X: a, Y: b}
}

func orBuild(a, b constraint.Expr) constraint.Expr {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &constraint.OrExpr{X: a, Y: b}
}

func sameBuild(a, b constraint.Expr) bool {
	if a == nil || b == nil {
		return a == b
	}
	var tags []string
	collectBuildTags(&tags, a)
	collectBuildTags(&tags, b)
	slices.Sort(tags)
	tags = slices.Compact(tags)
	if len(tags) <= 10 {
		for mask := 0; mask < 1<<len(tags); mask++ {
			has := func(tag string) bool {
				i, ok := slices.BinarySearch(tags, tag)
				return ok && mask&(1<<i) != 0
			}
			if a.Eval(has) != b.Eval(has) {
				return false
			}
		}
		return true
	}
	return canonicalBuild(a) == canonicalBuild(b)
}

func collectBuildTags(tags *[]string, expr constraint.Expr) {
	switch e := expr.(type) {
	case *constraint.TagExpr:
		*tags = append(*tags, e.Tag)
	case *constraint.NotExpr:
		collectBuildTags(tags, e.X)
	case *constraint.AndExpr:
		collectBuildTags(tags, e.X)
		collectBuildTags(tags, e.Y)
	case *constraint.OrExpr:
		collectBuildTags(tags, e.X)
		collectBuildTags(tags, e.Y)
	}
}

func canonicalBuild(expr constraint.Expr) string {
	switch e := expr.(type) {
	case *constraint.TagExpr:
		return e.Tag
	case *constraint.NotExpr:
		if _, ok := e.X.(*constraint.TagExpr); ok {
			return "!" + canonicalBuild(e.X)
		}
		return "!(" + canonicalBuild(e.X) + ")"
	case *constraint.AndExpr:
		terms := flattenAnd(nil, e)
		slices.Sort(terms)
		return strings.Join(slices.Compact(terms), " && ")
	case *constraint.OrExpr:
		terms := flattenOr(nil, e)
		slices.Sort(terms)
		return strings.Join(slices.Compact(terms), " || ")
	default:
		return expr.String()
	}
}

func flattenAnd(terms []string, expr constraint.Expr) []string {
	if and, ok := expr.(*constraint.AndExpr); ok {
		return flattenAnd(flattenAnd(terms, and.X), and.Y)
	}
	if _, ok := expr.(*constraint.OrExpr); ok {
		return append(terms, "("+canonicalBuild(expr)+")")
	}
	return append(terms, canonicalBuild(expr))
}

func flattenOr(terms []string, expr constraint.Expr) []string {
	if or, ok := expr.(*constraint.OrExpr); ok {
		return flattenOr(flattenOr(terms, or.X), or.Y)
	}
	return append(terms, canonicalBuild(expr))
}
