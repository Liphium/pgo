package checker

import (
	"fmt"
	"go/constant"
	"go/token"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// PermParam represents a single non-permission parameter passed to pgo.Allow, pgo.Uses, pgo.Enter, or pgo.Exit.
type PermParam struct {
	Val   ssa.Value
	Const constant.Value
}

// PermCall represents a single permission requirement or grant extracted from a pgo.Allow, pgo.Uses, pgo.Enter, or pgo.Exit call.
type PermCall struct {
	PermID      string
	PermName    string
	PermPkgPath string
	PermPkgName string
	Params      []PermParam
	Pos         token.Pos
	RootIdx     int
}

// Format renders a human-readable summary of the permission call (e.g. "PermGet(user2)" or "PermGet").
func (p PermCall) Format() string {
	if len(p.Params) == 0 {
		return p.PermName
	}
	parts := make([]string, len(p.Params))
	for i, param := range p.Params {
		if param.Const != nil {
			parts[i] = param.Const.ExactString()
		} else if param.Val != nil && param.Val.Name() != "" {
			parts[i] = param.Val.Name()
		} else {
			parts[i] = "_"
		}
	}
	return fmt.Sprintf("%s(%s)", p.PermName, strings.Join(parts, ", "))
}

// parsePermCalls extracts one or more PermCalls from a call to pgo.<kind> ("Allow", "Uses", "Enter", or "Exit"). Arguments of type pgo.perm become permissions; all other arguments become shared Params.
func parsePermCalls(call *ssa.Call, kind string) ([]PermCall, bool, bool) {
	if !isPgoCall(call, kind) {
		return nil, false, false
	}
	if len(call.Call.Args) == 0 {
		return nil, true, false
	}

	rawArgs, ok := unpackVariadicArgs(call.Call.Args[0])
	if !ok || len(rawArgs) == 0 {
		return nil, true, false
	}

	var perms []*ssa.Global
	var params []PermParam
	for _, raw := range rawArgs {
		v := unwrapInterface(raw)
		if isPermType(v.Type()) {
			g := unwrapPermGlobal(v)
			if g == nil {
				return nil, true, false
			}
			perms = append(perms, g)
			continue
		}
		var cv constant.Value
		if c, ok := v.(*ssa.Const); ok && c.Value != nil {
			cv = c.Value
		}
		params = append(params, PermParam{Val: v, Const: cv})
	}

	if len(perms) == 0 {
		return nil, true, false
	}

	calls := make([]PermCall, len(perms))
	for i, g := range perms {
		var pkgPath, pkgName string
		if g.Pkg != nil && g.Pkg.Pkg != nil {
			pkgPath = g.Pkg.Pkg.Path()
			pkgName = g.Pkg.Pkg.Name()
		}
		calls[i] = PermCall{
			PermID:      permID(g),
			PermName:    g.Name(),
			PermPkgPath: pkgPath,
			PermPkgName: pkgName,
			Params:      params,
			Pos:         call.Pos(),
		}
	}
	return calls, true, true
}

// parseAllowLib extracts one or more library path strings from a variadic pgo.AllowLib("...", "...") call.
func parseAllowLib(call *ssa.Call) ([]string, bool, bool) {
	if !isPgoCall(call, "AllowLib") {
		return nil, false, false
	}
	if len(call.Call.Args) == 0 {
		return nil, true, false
	}
	rawArgs, ok := unpackVariadicArgs(call.Call.Args[0])
	if !ok || len(rawArgs) == 0 {
		return nil, true, false
	}
	libs := make([]string, 0, len(rawArgs))
	for _, raw := range rawArgs {
		c, ok := raw.(*ssa.Const)
		if !ok || c.Value == nil || c.Value.Kind() != constant.String {
			return nil, true, false
		}
		libs = append(libs, constant.StringVal(c.Value))
	}
	return libs, true, true
}

// extractFuncDecls collects all pgo.Allow, pgo.AllowLib, and top-level pgo.Uses declarations in fn.
func extractFuncDecls(fn *ssa.Function) (allows []PermCall, uses []PermCall, allowLibs map[string]bool, allowLibPos map[string]token.Pos, unresolved []token.Pos) {
	allowLibs = make(map[string]bool)
	allowLibPos = make(map[string]token.Pos)
	for bi, block := range fn.Blocks {
		for _, instr := range block.Instrs {
			call, ok := instr.(*ssa.Call)
			if !ok {
				continue
			}
			if pcs, matched, resolved := parsePermCalls(call, "Allow"); matched {
				if !resolved {
					unresolved = append(unresolved, call.Pos())
				} else {
					for _, pc := range pcs {
						pc.RootIdx = len(allows)
						allows = append(allows, pc)
					}
				}
				continue
			}
			if bi == 0 {
				if pcs, matched, resolved := parsePermCalls(call, "Uses"); matched && resolved {
					for _, pc := range pcs {
						pc.RootIdx = -1
						uses = append(uses, pc)
					}
					continue
				}
			}
			if libs, matched, resolved := parseAllowLib(call); matched {
				if !resolved {
					unresolved = append(unresolved, call.Pos())
				} else {
					for _, lib := range libs {
						allowLibs[lib] = true
						if _, exists := allowLibPos[lib]; !exists {
							allowLibPos[lib] = call.Pos()
						}
					}
				}
				continue
			}
		}
	}
	return allows, uses, allowLibs, allowLibPos, unresolved
}

// extractDirectCallees returns the set of static callee IDs invoked inside fn.
func extractDirectCallees(fn *ssa.Function) []string {
	seen := make(map[string]struct{})
	var callees []string

	for _, block := range fn.Blocks {
		for _, instr := range block.Instrs {
			call, ok := instr.(*ssa.Call)
			if !ok {
				continue
			}
			callee := call.Call.StaticCallee()
			if callee == nil || isPgoAnyCall(call) {
				continue
			}
			id := funcID(callee)
			if _, exists := seen[id]; !exists {
				seen[id] = struct{}{}
				callees = append(callees, id)
			}
		}
	}

	return callees
}

func isPgoAnyCall(call *ssa.Call) bool {
	callee := call.Call.StaticCallee()
	return callee != nil && callee.Pkg != nil && callee.Pkg.Pkg != nil && callee.Pkg.Pkg.Path() == pgoPkgPath
}

// funcID returns a stable, unique identifier for an SSA function.
func funcID(fn *ssa.Function) string {
	return fn.String()
}
