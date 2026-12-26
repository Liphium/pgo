package checker

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// FuncInfo stores the indexed permission metadata for a single function, method, or closure.
type FuncInfo struct {
	ID                string
	Name              string
	PkgPath           string
	ModulePath        string
	File              string
	Fset              *token.FileSet
	Files             []*ast.File
	InsertPos         token.Position
	AllowLibInsertPos token.Position
	AllowLibHasArgs   bool
	Allows            []PermCall
	Uses              []PermCall
	AllowLibs         map[string]bool
	AllowLibPos       map[string]token.Pos
	UnresolvedAllows  []token.Pos
	Calls             []string
	SSA               *ssa.Function
	IsTarget          bool
}

// Index holds the in-memory permission graph and per-function metadata so packages can be incrementally updated and re-checked.
type Index struct {
	prog          *ssa.Program
	perms         *PermGraph
	funcs         map[string]*FuncInfo
	byPkg         map[string][]string
	callers       map[string]map[string]struct{}
	concreteTypes map[string][]types.Type
	pgoPkgs       map[string]bool
}

// NewIndex creates an empty Index.
func NewIndex() *Index {
	return &Index{
		perms:         &PermGraph{parents: make(map[string][]string)},
		funcs:         make(map[string]*FuncInfo),
		byPkg:         make(map[string][]string),
		callers:       make(map[string]map[string]struct{}),
		concreteTypes: make(map[string][]types.Type),
		pgoPkgs:       make(map[string]bool),
	}
}

// UpdatePackages builds SSA for the given packages and updates their functions, methods, closures, and permissions in the index.
func (idx *Index) UpdatePackages(pkgs []*packages.Package) {
	if len(pkgs) == 0 {
		return
	}

	fset := pkgs[0].Fset
	prog, ssaPkgs := ssautil.AllPackages(pkgs, ssa.InstantiateGenerics)
	builtPkgs := buildTargetSSA(prog, pkgs, ssaPkgs)
	idx.prog = prog

	extracted := ExtractPerms(builtPkgs)
	for perm, parents := range extracted.parents {
		idx.perms.parents[perm] = parents
	}

	pkgByPath := make(map[string]*packages.Package, len(pkgs))
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		if p != nil {
			pkgByPath[p.PkgPath] = p
		}
	})

	targetSet := make(map[*ssa.Package]bool, len(ssaPkgs))
	for _, ssaPkg := range ssaPkgs {
		if ssaPkg != nil {
			targetSet[ssaPkg] = true
		}
	}

	indexedPkgs := make(map[*ssa.Package]*packages.Package, len(builtPkgs))
	for _, ssaPkg := range builtPkgs {
		if ssaPkg == nil || ssaPkg.Pkg == nil {
			continue
		}
		pkgPath := ssaPkg.Pkg.Path()
		indexedPkgs[ssaPkg] = pkgByPath[pkgPath]
		idx.removePackage(pkgPath)
		idx.indexConcreteTypes(pkgPath, ssaPkg)
		idx.pgoPkgs[pkgPath] = true
	}

	for fn := range ssautil.AllFunctions(prog) {
		if fn.Pkg == nil {
			continue
		}
		origPkg, ok := indexedPkgs[fn.Pkg]
		if !ok {
			continue
		}
		idx.indexFunction(fn.Pkg.Pkg.Path(), origPkg, fset, fn, targetSet[fn.Pkg])
	}
}

// buildTargetSSA builds SSA for the target packages, packages in their Go modules, and any imported packages that use pgo, skipping other external dependencies and stdlib.
func buildTargetSSA(prog *ssa.Program, pkgs []*packages.Package, ssaPkgs []*ssa.Package) []*ssa.Package {
	modulePaths := make(map[string]bool)
	for _, p := range pkgs {
		if p != nil && p.Module != nil && p.Module.Path != "" {
			modulePaths[p.Module.Path] = true
		}
	}

	var builtList []*ssa.Package
	built := make(map[*ssa.Package]bool, len(ssaPkgs))
	for _, ssaPkg := range ssaPkgs {
		if ssaPkg != nil {
			ssaPkg.Build()
			built[ssaPkg] = true
			builtList = append(builtList, ssaPkg)
		}
	}

	pgoMemo := make(map[*types.Package]bool)
	for _, ssaPkg := range prog.AllPackages() {
		if ssaPkg == nil || ssaPkg.Pkg == nil || built[ssaPkg] {
			continue
		}
		pkgPath := ssaPkg.Pkg.Path()
		shouldBuild := importsPgo(ssaPkg.Pkg, pgoMemo)
		if !shouldBuild {
			for mod := range modulePaths {
				if pkgPath == mod || strings.HasPrefix(pkgPath, mod+"/") {
					shouldBuild = true
					break
				}
			}
		}
		if shouldBuild {
			ssaPkg.Build()
			built[ssaPkg] = true
			builtList = append(builtList, ssaPkg)
		}
	}

	return builtList
}

func importsPgo(pkg *types.Package, memo map[*types.Package]bool) bool {
	if pkg == nil {
		return false
	}
	if res, ok := memo[pkg]; ok {
		return res
	}
	memo[pkg] = false
	for _, imp := range pkg.Imports() {
		if imp.Path() == pgoPkgPath || importsPgo(imp, memo) {
			memo[pkg] = true
			return true
		}
	}
	return false
}

func (idx *Index) indexFunction(pkgPath string, origPkg *packages.Package, fset *token.FileSet, fn *ssa.Function, isTarget bool) {
	id := funcID(fn)
	file := ""
	if fset != nil && fn.Pos().IsValid() {
		file = fset.Position(fn.Pos()).Filename
	}

	var files []*ast.File
	var typesInfo *types.Info
	modulePath := ""
	if origPkg != nil {
		files = origPkg.Syntax
		typesInfo = origPkg.TypesInfo
		if origPkg.Module != nil {
			modulePath = origPkg.Module.Path
		}
	}

	insertPos := findFuncInsertPos(fset, fn)
	allowLibInsertPos, allowLibHasArgs := findAllowLibInsertPos(fset, typesInfo, fn)
	allows, uses, allowLibs, allowLibPos, unresolved := extractFuncDecls(fn)
	callees := extractDirectCallees(fn)
	info := &FuncInfo{
		ID:                id,
		Name:              fn.Name(),
		PkgPath:           pkgPath,
		ModulePath:        modulePath,
		File:              file,
		Fset:              fset,
		Files:             files,
		InsertPos:         insertPos,
		AllowLibInsertPos: allowLibInsertPos,
		AllowLibHasArgs:   allowLibHasArgs,
		Allows:            allows,
		Uses:              uses,
		AllowLibs:         allowLibs,
		AllowLibPos:       allowLibPos,
		UnresolvedAllows:  unresolved,
		Calls:             callees,
		SSA:               fn,
		IsTarget:          isTarget,
	}

	idx.funcs[id] = info
	idx.byPkg[pkgPath] = append(idx.byPkg[pkgPath], id)

	for _, calleeID := range callees {
		if idx.callers[calleeID] == nil {
			idx.callers[calleeID] = make(map[string]struct{})
		}
		idx.callers[calleeID][id] = struct{}{}
	}
}

// findFuncInsertPos returns the position right after the opening '{' of fn's body so quick-fixes can insert a new pgo.Allow(...) line at the start of the function.
func findFuncInsertPos(fset *token.FileSet, fn *ssa.Function) token.Position {
	if fset == nil || fn.Syntax() == nil {
		return token.Position{}
	}
	var body *ast.BlockStmt
	switch s := fn.Syntax().(type) {
	case *ast.FuncDecl:
		body = s.Body
	case *ast.FuncLit:
		body = s.Body
	}
	if body == nil {
		return token.Position{}
	}
	pos := fset.Position(body.Lbrace)
	pos.Line++
	pos.Column = 1
	return pos
}

// findAllowLibInsertPos returns the position inside an existing leading pgo.AllowLib(...) call where a new library argument can be appended, along with whether the call already has arguments.
func findAllowLibInsertPos(fset *token.FileSet, info *types.Info, fn *ssa.Function) (token.Position, bool) {
	if fset == nil || info == nil || fn.Syntax() == nil {
		return token.Position{}, false
	}
	var body *ast.BlockStmt
	switch s := fn.Syntax().(type) {
	case *ast.FuncDecl:
		body = s.Body
	case *ast.FuncLit:
		body = s.Body
	}
	if body == nil {
		return token.Position{}, false
	}
	for _, stmt := range body.List {
		exprStmt, ok := stmt.(*ast.ExprStmt)
		if !ok {
			break
		}
		call, ok := exprStmt.X.(*ast.CallExpr)
		if !ok {
			break
		}
		kind := pgoCallKind(info, call)
		if kind == "" {
			break
		}
		if kind == "AllowLib" {
			if len(call.Args) > 0 {
				return fset.Position(call.Args[len(call.Args)-1].End()), true
			}
			return fset.Position(call.Rparen), false
		}
	}
	return token.Position{}, false
}

func (idx *Index) removePackage(pkgPath string) {
	oldIDs, ok := idx.byPkg[pkgPath]
	if !ok {
		return
	}
	for _, id := range oldIDs {
		if oldInfo, exists := idx.funcs[id]; exists {
			for _, calleeID := range oldInfo.Calls {
				delete(idx.callers[calleeID], id)
			}
		}
		delete(idx.funcs, id)
	}
	delete(idx.byPkg, pkgPath)
	delete(idx.concreteTypes, pkgPath)
}

func (idx *Index) indexConcreteTypes(pkgPath string, ssaPkg *ssa.Package) {
	var list []types.Type
	for _, mem := range ssaPkg.Members {
		tp, ok := mem.(*ssa.Type)
		if !ok {
			continue
		}
		if _, isIface := tp.Type().Underlying().(*types.Interface); isIface {
			continue
		}
		list = append(list, tp.Type(), types.NewPointer(tp.Type()))
	}
	idx.concreteTypes[pkgPath] = list
}

// resolveInterfaceTargets returns the concrete *ssa.Function method implementations for an interface invoke call. If concreteType is known, only that implementation is returned; otherwise all indexed concrete types implementing the interface are returned.
func (idx *Index) resolveInterfaceTargets(call *ssa.Call, concreteType types.Type) []*ssa.Function {
	if idx.prog == nil || !call.Call.IsInvoke() {
		return nil
	}
	method := call.Call.Method
	if method == nil {
		return nil
	}

	if concreteType != nil {
		if fn := idx.prog.LookupMethod(concreteType, method.Pkg(), method.Name()); fn != nil {
			return []*ssa.Function{fn}
		}
	}

	iface, ok := call.Call.Value.Type().Underlying().(*types.Interface)
	if !ok {
		return nil
	}

	seen := make(map[string]bool)
	var targets []*ssa.Function
	for _, typeList := range idx.concreteTypes {
		for _, t := range typeList {
			if !types.Implements(t, iface) {
				continue
			}
			fn := idx.prog.LookupMethod(t, method.Pkg(), method.Name())
			if fn == nil {
				continue
			}
			id := funcID(fn)
			if !seen[id] {
				seen[id] = true
				targets = append(targets, fn)
			}
		}
	}
	return targets
}

// Perms returns the index's permission graph.
func (idx *Index) Perms() *PermGraph {
	return idx.perms
}

// Funcs returns all indexed functions.
func (idx *Index) Funcs() map[string]*FuncInfo {
	return idx.funcs
}
