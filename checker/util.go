package checker

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

const pgoPkgPath = "github.com/Liphium/pgo"

// isPgoCall reports whether call is a static call to github.com/Liphium/pgo.<name>.
func isPgoCall(call *ssa.Call, name string) bool {
	callee := call.Call.StaticCallee()
	if callee == nil || callee.Pkg == nil || callee.Pkg.Pkg == nil {
		return false
	}
	return callee.Pkg.Pkg.Path() == pgoPkgPath && callee.Name() == name
}

// permID returns a stable, cross-snapshot identifier for a permission global.
func permID(g *ssa.Global) string {
	if g.Pkg != nil && g.Pkg.Pkg != nil {
		return g.Pkg.Pkg.Path() + "." + g.Name()
	}
	return g.Name()
}

// unwrapPermGlobal extracts the underlying *ssa.Global from a loaded global (*PermGet).
func unwrapPermGlobal(v ssa.Value) *ssa.Global {
	if unop, ok := v.(*ssa.UnOp); ok && unop.Op == token.MUL {
		if g, ok := unop.X.(*ssa.Global); ok {
			return g
		}
	}
	return nil
}

// unpackVariadicArgs extracts element values in index order from a variadic slice parameter. It returns (nil, true) for a genuinely empty nil slice and (nil, false) if the slice cannot be statically unpacked.
func unpackVariadicArgs(sliceVal ssa.Value) ([]ssa.Value, bool) {
	if c, ok := sliceVal.(*ssa.Const); ok && c.IsNil() {
		return nil, true
	}

	slice, ok := sliceVal.(*ssa.Slice)
	if !ok {
		return nil, false
	}

	alloc, ok := slice.X.(*ssa.Alloc)
	if !ok || alloc.Referrers() == nil {
		return nil, false
	}

	byIdx := make(map[int]ssa.Value)
	maxIdx := -1
	for _, ref := range *alloc.Referrers() {
		idx, ok := ref.(*ssa.IndexAddr)
		if !ok || idx.Referrers() == nil {
			continue
		}
		ic, ok := idx.Index.(*ssa.Const)
		if !ok || ic.Value == nil || ic.Value.Kind() != constant.Int {
			return nil, false
		}
		pos, ok := constant.Int64Val(ic.Value)
		if !ok || pos < 0 {
			return nil, false
		}
		for _, idxRef := range *idx.Referrers() {
			if store, ok := idxRef.(*ssa.Store); ok && store.Addr == idx {
				byIdx[int(pos)] = store.Val
				if int(pos) > maxIdx {
					maxIdx = int(pos)
				}
			}
		}
	}

	if maxIdx < 0 {
		return nil, true
	}

	args := make([]ssa.Value, maxIdx+1)
	for i := 0; i <= maxIdx; i++ {
		val, exists := byIdx[i]
		if !exists {
			return nil, false
		}
		args[i] = val
	}
	return args, true
}

// isPermType reports whether t is github.com/Liphium/pgo.perm.
func isPermType(t types.Type) bool {
	named, ok := t.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
		return false
	}
	return named.Obj().Pkg().Path() == pgoPkgPath && named.Obj().Name() == "perm"
}

// unwrapInterface strips *ssa.MakeInterface wrappers inserted when boxing arguments into ...any.
func unwrapInterface(v ssa.Value) ssa.Value {
	for {
		mi, ok := v.(*ssa.MakeInterface)
		if !ok {
			return v
		}
		v = mi.X
	}
}

// sliceOrigin traces a value loaded from a slice element (e.g. users[i] or for _, u := range users) back to the underlying slice value, or returns nil if v is not a slice element.
func sliceOrigin(v ssa.Value) ssa.Value {
	unop, ok := v.(*ssa.UnOp)
	if !ok || unop.Op != token.MUL {
		return nil
	}
	idx, ok := unop.X.(*ssa.IndexAddr)
	if !ok {
		return nil
	}
	return idx.X
}

// findCallRange locates the full [Start, End] token.Position of the *ast.CallExpr containing pos (typically the '(' pos of an SSA Call).
func findCallRange(fset *token.FileSet, files []*ast.File, pos token.Pos) (token.Position, token.Position) {
	if fset == nil || !pos.IsValid() {
		return token.Position{}, token.Position{}
	}
	var best *ast.CallExpr
	for _, file := range files {
		if pos < file.Pos() || pos > file.End() {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if n == nil || pos < n.Pos() || pos > n.End() {
				return false
			}
			if call, ok := n.(*ast.CallExpr); ok {
				if best == nil || (call.End()-call.Pos()) < (best.End()-best.Pos()) {
					best = call
				}
			}
			return true
		})
	}
	if best != nil {
		return fset.Position(best.Pos()), fset.Position(best.End())
	}
	p := fset.Position(pos)
	return p, p
}
