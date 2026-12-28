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
	name   string
	file   *ast.File
	build  constraint.Expr
	active bool
}

type checkAlias struct {
	file *ast.File
	expr ast.Expr
}

// Parse all non-test check and assert sources (active and inactive) to plan
// per-source wrapper files without evaluating cross-target build algebra.
func (p *pairs) loadPairSources(dir string, checkPkg, assertPkg pairPackage) error {
	asserts, err := p.pairSources(dir, "assert", assertPkg)
	if err != nil {
		return err
	}
	for _, src := range asserts {
		p.assertNames[strings.ToLower(src.name)] = true
		if src.active {
			p.assertFiles = append(p.assertFiles, src.file)
		}
		buildKey := canonicalBuild(src.build)
		for name, obj := range src.file.Scope.Objects {
			p.assertDeclared[name] = true
			if obj.Kind != ast.Fun {
				continue
			}
			if p.handwritten[name] == nil {
				p.handwritten[name] = make(map[string]bool)
			}
			p.handwritten[name][buildKey] = true
		}
	}

	checks, err := p.pairSources(dir, "check", checkPkg)
	if err != nil {
		return err
	}
	aliases := make(map[string][]checkAlias)
	definedTypes := make(map[string]bool)
	for _, src := range checks {
		for name, obj := range src.file.Scope.Objects {
			p.checkDecls[name] = true
			if spec, ok := obj.Decl.(*ast.TypeSpec); ok {
				if spec.Assign.IsValid() {
					aliases[name] = append(aliases[name], checkAlias{file: src.file, expr: spec.Type})
				} else {
					definedTypes[name] = true
				}
			}
		}
	}

	for _, src := range checks {
		buildKey := canonicalBuild(src.build)
		var funcs []*ast.FuncDecl
		for _, decl := range src.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() {
				continue
			}
			name := fn.Name.Name
			if src.active {
				if p.activeChecks[name] == nil {
					continue
				}
			} else {
				isBool, certain := p.boolResult(src.file, fn.Type.Results, aliases, definedTypes)
				if !isBool {
					continue
				}
				if !certain && fn.Type.Params.NumFields() == 0 {
					continue
				}
			}
			if overrides := p.handwritten[name]; overrides[""] || overrides[buildKey] {
				continue
			}
			if err := p.validateCheckParam(src.active, fn); err != nil {
				return err
			}
			funcs = append(funcs, fn)
		}
		if len(funcs) == 0 {
			continue
		}
		outName, extraTags, err := generatedPairFile(src.name)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(dir, "check", src.name), err)
		}
		p.planned = append(p.planned, plannedFile{
			outName:   outName,
			extraTags: extraTags,
			source:    src,
			funcs:     funcs,
		})
	}
	return nil
}

func (p *pairs) validateCheckParam(active bool, fn *ast.FuncDecl) error {
	name := fn.Name.Name
	if fn.Type.Params.NumFields() == 0 {
		return fmt.Errorf("cannot generate assert.%s: check.%s needs a test parameter", name, name)
	}
	if !active {
		return nil
	}
	typed := p.activeChecks[name]
	if typed == nil {
		return nil
	}
	sig := typed.Type().(*types.Signature)
	if !hasTestMethods(sig.Params().At(0).Type()) {
		return fmt.Errorf("cannot generate assert.%s: check.%s's first parameter must implement Helper() and FailNow()", name, name)
	}
	return nil
}

// Excluded files have no export data. Follow package-local and imported bool
// aliases without trying to type-check mutually exclusive files as one package.
// When an imported type cannot be resolved under this build, treat it as a
// potential bool check (certain=false) so inactive target-specific bool aliases
// still get wrappers.
func (p *pairs) boolResult(file *ast.File, results *ast.FieldList, aliases map[string][]checkAlias, definedTypes map[string]bool) (isBool, certain bool) {
	if results.NumFields() != 1 {
		return false, true
	}
	return p.isBoolExpr(file, results.List[0].Type, aliases, definedTypes, make(map[string]bool))
}

func (p *pairs) isBoolExpr(file *ast.File, expr ast.Expr, aliases map[string][]checkAlias, definedTypes map[string]bool, seen map[string]bool) (isBool, certain bool) {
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
				return true, true
			}
			if defs := aliases[e.Name]; len(defs) != 0 {
				if seen[e.Name] {
					return false, true
				}
				seen[e.Name] = true
				uncertain := false
				for _, def := range defs {
					ok, sure := p.isBoolExpr(def.file, def.expr, aliases, definedTypes, seen)
					if ok && sure {
						return true, true
					}
					if ok {
						uncertain = true
					}
				}
				return uncertain, !uncertain
			}
			if definedTypes[e.Name] || types.Universe.Lookup(e.Name) != nil {
				return false, true
			}
			return p.dotImportIsBool(file, e.Name)
		case *ast.SelectorExpr:
			pkgIdent, ok := e.X.(*ast.Ident)
			if !ok {
				return false, true
			}
			return p.importedTypeIsBool(file, pkgIdent.Name, e.Sel.Name)
		default:
			return false, true
		}
	}
}

func (p *pairs) dotImportIsBool(file *ast.File, typeName string) (isBool, certain bool) {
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
		if ok, found := pkgTypeIsBool(pkg, typeName); found {
			return ok, true
		}
	}
	return unresolved, !unresolved
}

func (p *pairs) importedTypeIsBool(file *ast.File, pkgIdent, typeName string) (isBool, certain bool) {
	if pkgIdent == "C" {
		return false, true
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
					return true, false
				}
				ok, found := pkgTypeIsBool(pkg, typeName)
				if !found {
					return true, false
				}
				return ok, true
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
			ok, found := pkgTypeIsBool(pkg, typeName)
			if !found {
				return true, false
			}
			return ok, true
		}
	}
	return unresolved, !unresolved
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
			if sub == "assert" && isGeneratedPairFile(name) || strings.HasSuffix(name, "_test.go") {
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
			sources = append(sources, pairSource{name: name, file: file, build: condition, active: group.active})
		}
	}
	slices.SortFunc(sources, func(a, b pairSource) int {
		return strings.Compare(a.name, b.name)
	})
	return sources, nil
}

// Ask go/build which implicit OS/arch filename suffixes restrict name. An empty
// target matches none of them; adding each suffix as a tag also handles _GOOS_GOARCH.
// Supply a package-only header so explicit constraints don't interfere.
func filenameTags(name string) ([]string, error) {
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
	return ctx.BuildTags, nil
}

func hasCgoImport(file *ast.File) bool {
	for _, imp := range file.Imports {
		if imp.Path.Value == `"C"` {
			return true
		}
	}
	return false
}

type explicitBuild struct {
	goBuildLine string
	goBuildExpr constraint.Expr
	plusLines   []string
	plusExpr    constraint.Expr
}

func parseExplicitBuild(file *ast.File) (explicitBuild, error) {
	var out explicitBuild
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
				return explicitBuild{}, err
			}
			if modern {
				if out.goBuildExpr != nil {
					return explicitBuild{}, fmt.Errorf("multiple //go:build lines")
				}
				out.goBuildLine = line
				out.goBuildExpr = expr
				continue
			}
			out.plusLines = append(out.plusLines, line)
			out.plusExpr = andBuild(out.plusExpr, expr)
		}
	}
	return out, nil
}

func pairBuild(name string, file *ast.File) (constraint.Expr, error) {
	tags, err := filenameTags(name)
	if err != nil {
		return nil, err
	}
	var implicit constraint.Expr
	for _, tag := range tags {
		implicit = andBuild(implicit, &constraint.TagExpr{Tag: tag})
	}
	if hasCgoImport(file) {
		implicit = andBuild(implicit, &constraint.TagExpr{Tag: "cgo"})
	}
	eb, err := parseExplicitBuild(file)
	if err != nil {
		return nil, err
	}
	explicit := eb.goBuildExpr
	if explicit == nil {
		explicit = eb.plusExpr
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

func requiresTag(expr constraint.Expr, tag string) bool {
	switch e := expr.(type) {
	case *constraint.TagExpr:
		return e.Tag == tag
	case *constraint.AndExpr:
		return requiresTag(e.X, tag) || requiresTag(e.Y, tag)
	default:
		return false
	}
}

func canonicalBuild(expr constraint.Expr) string {
	if expr == nil {
		return ""
	}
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
