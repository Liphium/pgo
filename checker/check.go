package checker

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
)

// Test loads and checks the given package patterns (or the entire current Go module when no patterns are provided) and fails t if any load errors or permission violations are found.
func Test(t testing.TB, patterns ...string) {
	t.Helper()

	cfg := &packages.Config{
		Mode: packages.LoadAllSyntax | packages.NeedModule,
	}
	if len(patterns) == 0 {
		patterns = []string{"./..."}
		if root := findModuleRoot(); root != "" {
			cfg.Dir = root
		}
	}

	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		t.Fatalf("pgo: failed to load packages: %v", err)
	}

	var pkgErrs []string
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			pkgErrs = append(pkgErrs, fmt.Sprintf("%s: %v", p.PkgPath, e))
		}
	})
	if len(pkgErrs) > 0 {
		t.Fatalf("pgo: package errors:\n%s", strings.Join(pkgErrs, "\n"))
	}

	violations := CheckPlacement(pkgs)
	idx := NewIndex()
	idx.UpdatePackages(pkgs)
	violations = append(violations, idx.CheckAll()...)

	if len(violations) > 0 {
		var sb strings.Builder
		fmt.Fprintf(&sb, "pgo: found %d permission violation(s):", len(violations))
		for _, v := range violations {
			fmt.Fprintf(&sb, "\n  %s", v.String())
			if v.Suggestion != "" {
				fmt.Fprintf(&sb, " (hint: add %s)", v.Suggestion)
			}
		}
		t.Fatal(sb.String())
	}
}

func findModuleRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

type entryContext struct {
	info       *FuncInfo
	callPos    token.Pos
	callArgs   []ssa.Value
	allowed    []string
	allowLibs  map[string]bool
	usedAllows map[int]bool
	usedLibs   map[string]bool
}

// CheckAll verifies every target function in the index that declares at least one pgo.Allow or pgo.AllowLib.
func (idx *Index) CheckAll() []Violation {
	var violations []Violation
	for id, info := range idx.funcs {
		if !info.IsTarget || !isEntrypoint(info) {
			continue
		}
		violations = append(violations, idx.CheckFunction(id)...)
	}
	return violations
}

// CheckAffected re-checks all entrypoint functions in pkgPath as well as any upstream callers that declare pgo.Allow or pgo.AllowLib.
func (idx *Index) CheckAffected(pkgPath string) []Violation {
	visited := make(map[string]bool)
	queue := append([]string(nil), idx.byPkg[pkgPath]...)
	for _, id := range queue {
		visited[id] = true
	}

	var violations []Violation
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]

		if info, ok := idx.funcs[curr]; ok && info.IsTarget && isEntrypoint(info) {
			violations = append(violations, idx.CheckFunction(curr)...)
		}

		for callerID := range idx.callers[curr] {
			if !visited[callerID] {
				visited[callerID] = true
				queue = append(queue, callerID)
			}
		}
	}

	return violations
}

func isEntrypoint(info *FuncInfo) bool {
	return info != nil && (len(info.Allows) > 0 || len(info.AllowLibs) > 0 || len(info.UnresolvedAllows) > 0)
}

// CheckFunction runs the top-down permission check starting from a single entrypoint function.
func (idx *Index) CheckFunction(fnID string) []Violation {
	info, ok := idx.funcs[fnID]
	if !ok || info.SSA == nil || !isEntrypoint(info) {
		return nil
	}

	allowed := make([]string, len(info.Allows))
	for i, a := range info.Allows {
		allowed[i] = a.Format()
	}

	var violations []Violation
	for _, pos := range info.UnresolvedAllows {
		start, end := findCallRange(info.Fset, info.Files, pos)
		violations = append(violations, Violation{
			Position:  start,
			End:       end,
			Func:      info.Name,
			Message:   "pgo.Allow or pgo.AllowLib arguments could not be statically resolved",
			CallStack: []string{info.Name},
			Allowed:   allowed,
		})
	}

	ctx := entryContext{
		info:       info,
		allowed:    allowed,
		allowLibs:  info.AllowLibs,
		usedAllows: make(map[int]bool),
		usedLibs:   make(map[string]bool),
	}
	initialGrants := make([]PermCall, 0, len(info.Allows)+len(info.Uses))
	initialGrants = append(initialGrants, info.Allows...)
	initialGrants = append(initialGrants, info.Uses...)
	active := map[string]bool{info.ID: true}
	violations = append(violations, idx.walkFunc(ctx, info.SSA, info.Fset, info.Files, initialGrants, nil, nil, active, []string{info.Name})...)

	for i, allow := range info.Allows {
		if !ctx.usedAllows[i] {
			start, end := findCallRange(info.Fset, info.Files, allow.Pos)
			violations = append(violations, Violation{
				Position:  start,
				End:       end,
				Func:      info.Name,
				Message:   fmt.Sprintf("unnecessary permission %s", allow.Format()),
				CallStack: []string{info.Name},
				Allowed:   allowed,
				Warning:   true,
			})
		}
	}
	for lib := range info.AllowLibs {
		if !ctx.usedLibs[lib] {
			start, end := findCallRange(info.Fset, info.Files, info.AllowLibPos[lib])
			violations = append(violations, Violation{
				Position:  start,
				End:       end,
				Func:      info.Name,
				Message:   fmt.Sprintf("unnecessary pgo.AllowLib(%q)", lib),
				CallStack: []string{info.Name},
				Allowed:   allowed,
				Warning:   true,
			})
		}
	}

	return violations
}

type blockState struct {
	block   *ssa.BasicBlock
	entered map[string]int
}

func cloneEntered(m map[string]int) map[string]int {
	out := make(map[string]int, len(m))
	for k, v := range m {
		if v > 0 {
			out[k] = v
		}
	}
	return out
}

func enteredKey(block *ssa.BasicBlock, m map[string]int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d:", block.Index)
	for k, v := range m {
		if v > 0 {
			fmt.Fprintf(&b, "%s=%d;", k, v)
		}
	}
	return b.String()
}

func (idx *Index) walkFunc(
	ctx entryContext,
	fn *ssa.Function,
	fset *token.FileSet,
	files []*ast.File,
	grants []PermCall,
	knownConsts map[ssa.Value]constant.Value,
	knownTypes map[ssa.Value]types.Type,
	active map[string]bool,
	callStack []string,
) []Violation {
	if len(fn.Blocks) == 0 {
		return nil
	}

	var violations []Violation
	seenStates := make(map[string]bool)
	startState := blockState{block: fn.Blocks[0], entered: map[string]int{}}
	seenStates[enteredKey(startState.block, startState.entered)] = true
	worklist := []blockState{startState}

	for len(worklist) > 0 {
		state := worklist[0]
		worklist = worklist[1:]
		block := state.block
		entered := cloneEntered(state.entered)

		for _, instr := range block.Instrs {
			call, ok := instr.(*ssa.Call)
			if !ok {
				continue
			}

			if uses, matched, resolved := parsePermCalls(call, "Uses"); matched {
				if !resolved {
					violations = append(violations, makeEntryViolation(ctx, call.Pos(), fset, files, callStack, "pgo.Uses permission or arguments could not be statically resolved", "", ""))
				} else {
					for _, use := range uses {
						if !idx.isAllowed(grants, use, knownConsts, ctx.usedAllows) {
							violations = append(violations, makeMissingPermViolation(ctx, call.Pos(), fset, files, callStack, use, fn.Params))
						}
					}
				}
				continue
			}

			if enters, matched, resolved := parsePermCalls(call, "Enter"); matched {
				if !resolved {
					violations = append(violations, makeEntryViolation(ctx, call.Pos(), fset, files, callStack, "pgo.Enter permission or arguments could not be statically resolved", "", ""))
				} else {
					for _, enter := range enters {
						if !idx.isAllowed(grants, enter, knownConsts, ctx.usedAllows) {
							violations = append(violations, makeMissingPermViolation(ctx, call.Pos(), fset, files, callStack, enter, fn.Params))
						}
						entered[enter.PermID]++
					}
				}
				continue
			}

			if exits, matched, resolved := parsePermCalls(call, "Exit"); matched {
				if !resolved {
					violations = append(violations, makeEntryViolation(ctx, call.Pos(), fset, files, callStack, "pgo.Exit permission or arguments could not be statically resolved", "", ""))
				} else {
					for _, exit := range exits {
						if entered[exit.PermID] <= 0 {
							start, end := findCallRange(fset, files, call.Pos())
							violations = append(violations, Violation{
								Position:  start,
								End:       end,
								Func:      fn.Name(),
								Message:   fmt.Sprintf("pgo.Exit(%s) has no matching pgo.Enter", exit.PermName),
								CallStack: callStack,
								Allowed:   ctx.allowed,
							})
						} else {
							entered[exit.PermID]--
							if entered[exit.PermID] == 0 {
								delete(entered, exit.PermID)
							}
						}
					}
				}
				continue
			}

			if isPgoAnyCall(call) {
				continue
			}

			var callees []*ssa.Function
			var callArgs []ssa.Value
			if callee := call.Call.StaticCallee(); callee != nil {
				callees = []*ssa.Function{callee}
				callArgs = call.Call.Args
			} else if call.Call.IsInvoke() {
				concreteType := evalConcreteType(call.Call.Value, knownTypes)
				callees = idx.resolveInterfaceTargets(call, concreteType)
				callArgs = append([]ssa.Value{call.Call.Value}, call.Call.Args...)
			}

			currentPkgPath := ""
			if fn.Pkg != nil && fn.Pkg.Pkg != nil {
				currentPkgPath = fn.Pkg.Pkg.Path()
			}

			for _, callee := range callees {
				// Check cross-package calls: any package other than the entrypoint's own package (and pgo / pure stdlib) requires AllowLib.
				if callee.Pkg != nil && callee.Pkg.Pkg != nil {
					calleePkgPath := callee.Pkg.Pkg.Path()
					external := isExternalPackage(calleePkgPath, ctx.info.ModulePath, ctx.info.PkgPath)
					callerExternal := currentPkgPath != "" && isExternalPackage(currentPkgPath, ctx.info.ModulePath, ctx.info.PkgPath)
					crossPkg := calleePkgPath != ctx.info.PkgPath && calleePkgPath != currentPkgPath && calleePkgPath != pgoPkgPath
					if !callerExternal && (external || crossPkg) && !isPureStdlib(calleePkgPath) {
						if ctx.allowLibs[calleePkgPath] {
							ctx.usedLibs[calleePkgPath] = true
						} else {
							msg := fmt.Sprintf("package %q is not allowed (add pgo.AllowLib(%q))", calleePkgPath, calleePkgPath)
							sugg := fmt.Sprintf("pgo.AllowLib(%q)", calleePkgPath)
							v := makeEntryViolation(ctx, call.Pos(), fset, files, callStack, msg, calleePkgPath, sugg)
							if ctx.info.AllowLibInsertPos.IsValid() {
								v.InsertPos = ctx.info.AllowLibInsertPos
								if ctx.info.AllowLibHasArgs {
									v.InsertText = fmt.Sprintf(", %q", calleePkgPath)
								} else {
									v.InsertText = fmt.Sprintf("%q", calleePkgPath)
								}
							}
							violations = append(violations, v)
						}
					}
					if external && !idx.pgoPkgs[calleePkgPath] {
						continue
					}
				}

				calleeID := funcID(callee)
				calleeInfo := idx.funcs[calleeID]

				targetSSA := callee
				targetFset := fset
				targetFiles := files
				if calleeInfo != nil && calleeInfo.SSA != nil {
					targetSSA = calleeInfo.SSA
					targetFset = calleeInfo.Fset
					targetFiles = calleeInfo.Files
				}

				remappedGrants := remapGrants(grants, callArgs, targetSSA.Params, knownConsts)
				calleeConsts := remapConsts(callArgs, targetSSA.Params, knownConsts)
				calleeTypes := remapTypes(callArgs, targetSSA.Params, knownTypes)

				// Capture the top-level call site in the Allow entrypoint so nested violations highlight the call in the entrypoint.
				childCtx := ctx
				if len(callStack) == 1 {
					childCtx.callPos = call.Pos()
					childCtx.callArgs = callArgs
				}

				if calleeInfo != nil && isEntrypoint(calleeInfo) {
					for _, req := range calleeInfo.Allows {
						if !idx.isAllowed(remappedGrants, req, calleeConsts, ctx.usedAllows) {
							violations = append(violations, makeMissingPermViolation(childCtx, call.Pos(), fset, files, callStack, req, targetSSA.Params))
						}
					}
					for _, req := range calleeInfo.Uses {
						if !idx.isAllowed(remappedGrants, req, calleeConsts, ctx.usedAllows) {
							violations = append(violations, makeMissingPermViolation(childCtx, call.Pos(), fset, files, callStack, req, targetSSA.Params))
						}
					}
					continue
				}

				if active[calleeID] {
					continue
				}

				active[calleeID] = true
				childStack := append(append([]string(nil), callStack...), callee.Name())
				violations = append(violations, idx.walkFunc(childCtx, targetSSA, targetFset, targetFiles, remappedGrants, calleeConsts, calleeTypes, active, childStack)...)
				delete(active, calleeID)
			}
		}

		// Verify all pgo.Enter blocks are closed before returning from this function.
		if len(block.Instrs) > 0 {
			if ret, ok := block.Instrs[len(block.Instrs)-1].(*ssa.Return); ok && len(entered) > 0 {
				var unclosed []string
				for permID := range entered {
					parts := strings.Split(permID, ".")
					unclosed = append(unclosed, parts[len(parts)-1])
				}
				start, end := findCallRange(fset, files, ret.Pos())
				violations = append(violations, Violation{
					Position:  start,
					End:       end,
					Func:      fn.Name(),
					Message:   fmt.Sprintf("unclosed pgo.Enter block(s) before return: %s", strings.Join(unclosed, ", ")),
					CallStack: callStack,
					Allowed:   ctx.allowed,
				})
			}
		}

		for _, succ := range reachableSuccs(block, knownConsts) {
			nextKey := enteredKey(succ, entered)
			if !seenStates[nextKey] {
				seenStates[nextKey] = true
				worklist = append(worklist, blockState{block: succ, entered: cloneEntered(entered)})
			}
		}
	}

	return violations
}

func isExternalPackage(calleePkgPath, modulePath, entryPkgPath string) bool {
	if calleePkgPath == entryPkgPath || calleePkgPath == pgoPkgPath {
		return false
	}
	if modulePath != "" && (calleePkgPath == modulePath || strings.HasPrefix(calleePkgPath, modulePath+"/")) {
		return false
	}
	return true
}

func makeMissingPermViolation(ctx entryContext, localPos token.Pos, localFset *token.FileSet, localFiles []*ast.File, callStack []string, req PermCall, calleeParams []*ssa.Parameter) Violation {
	// Map the missing param back to the entrypoint's argument name for a clean suggestion when possible.
	paramNames := make([]string, 0, len(req.Params))
	for _, p := range req.Params {
		if p.Const != nil {
			paramNames = append(paramNames, p.Const.ExactString())
			continue
		}
		mappedName := ""
		if p.Val != nil && len(ctx.callArgs) > 0 {
			for i, cp := range calleeParams {
				if cp == p.Val && i < len(ctx.callArgs) && ctx.callArgs[i].Name() != "" {
					mappedName = ctx.callArgs[i].Name()
					break
				}
			}
		}
		if mappedName == "" && p.Val != nil {
			mappedName = p.Val.Name()
		}
		if mappedName != "" && !strings.HasPrefix(mappedName, "t") {
			paramNames = append(paramNames, mappedName)
		}
	}

	permName := req.PermName
	if req.PermPkgPath != "" && req.PermPkgPath != ctx.info.PkgPath && req.PermPkgName != "" {
		permName = req.PermPkgName + "." + req.PermName
	}

	missing := permName
	suggestion := fmt.Sprintf("pgo.Allow(%s)", permName)
	if len(paramNames) > 0 {
		argsStr := strings.Join(paramNames, ", ")
		missing = fmt.Sprintf("%s(%s)", permName, argsStr)
		suggestion = fmt.Sprintf("pgo.Allow(%s, %s)", permName, argsStr)
	}

	msg := fmt.Sprintf("missing permission %s", missing)
	return makeEntryViolation(ctx, localPos, localFset, localFiles, callStack, msg, missing, suggestion)
}

func makeEntryViolation(ctx entryContext, localPos token.Pos, localFset *token.FileSet, localFiles []*ast.File, callStack []string, msg, missing, suggestion string) Violation {
	pos := localPos
	fset := localFset
	files := localFiles
	if ctx.callPos.IsValid() {
		pos = ctx.callPos
		fset = ctx.info.Fset
		files = ctx.info.Files
	}

	start, end := findCallRange(fset, files, pos)
	return Violation{
		Position:   start,
		End:        end,
		Func:       ctx.info.Name,
		Message:    msg,
		CallStack:  callStack,
		Allowed:    ctx.allowed,
		Missing:    missing,
		Suggestion: suggestion,
		InsertPos:  ctx.info.InsertPos,
	}
}

// isAllowed reports whether any grant in grants satisfies the required permission and all of its parameters, recording the matched root grant index in usedAllows.
func (idx *Index) isAllowed(grants []PermCall, req PermCall, knownConsts map[ssa.Value]constant.Value, usedAllows map[int]bool) bool {
	for _, grant := range grants {
		if !idx.perms.Implies(grant.PermID, req.PermID) {
			continue
		}
		if len(grant.Params) == 0 {
			if usedAllows != nil {
				usedAllows[grant.RootIdx] = true
			}
			return true
		}
		if len(grant.Params) != len(req.Params) {
			continue
		}

		allMatch := true
		for i := range grant.Params {
			if !paramMatches(grant.Params[i], req.Params[i], knownConsts) {
				allMatch = false
				break
			}
		}
		if allMatch {
			if usedAllows != nil {
				usedAllows[grant.RootIdx] = true
			}
			return true
		}
	}
	return false
}

// paramMatches reports whether a granted parameter covers a required parameter.
func paramMatches(granted, required PermParam, knownConsts map[ssa.Value]constant.Value) bool {
	if granted.Val != nil && required.Val != nil {
		if granted.Val == required.Val {
			return true
		}
		if origin := sliceOrigin(required.Val); origin != nil && origin == granted.Val {
			return true
		}
	}

	gc := granted.Const
	if gc == nil && granted.Val != nil {
		gc = evalConst(granted.Val, knownConsts)
	}
	rc := required.Const
	if rc == nil && required.Val != nil {
		rc = evalConst(required.Val, knownConsts)
	}
	if gc != nil && rc != nil {
		return constEqual(gc, rc)
	}

	return false
}

// constEqual safely compares two go/constant values without panicking on incompatible kinds.
func constEqual(a, b constant.Value) bool {
	if a.Kind() == b.Kind() {
		return constant.Compare(a, token.EQL, b)
	}
	if isNumericConst(a) && isNumericConst(b) {
		return constant.Compare(a, token.EQL, b)
	}
	return false
}

func isNumericConst(v constant.Value) bool {
	switch v.Kind() {
	case constant.Int, constant.Float, constant.Complex:
		return true
	}
	return false
}

// remapGrants translates caller-frame grants into the callee's parameter frame, expanding combinations when one granted value is passed to multiple parameters.
func remapGrants(grants []PermCall, args []ssa.Value, params []*ssa.Parameter, knownConsts map[ssa.Value]constant.Value) []PermCall {
	var remapped []PermCall

	for _, grant := range grants {
		if len(grant.Params) == 0 {
			remapped = append(remapped, grant)
			continue
		}

		options := make([][]PermParam, len(grant.Params))
		possible := true
		for i, gp := range grant.Params {
			var opts []PermParam
			if c := gp.Const; c != nil {
				opts = append(opts, PermParam{Const: c})
			} else if gp.Val != nil {
				if c := evalConst(gp.Val, knownConsts); c != nil {
					opts = append(opts, PermParam{Const: c})
				}
			}

			if gp.Val != nil {
				for argIdx, arg := range args {
					if argIdx >= len(params) {
						break
					}
					if arg == gp.Val || sliceOrigin(arg) == gp.Val {
						opts = append(opts, PermParam{Val: params[argIdx]})
					}
				}
			}

			if len(opts) == 0 {
				possible = false
				break
			}
			options[i] = opts
		}
		if !possible {
			continue
		}

		combos := [][]PermParam{{}}
		for _, opts := range options {
			var next [][]PermParam
			for _, prefix := range combos {
				for _, opt := range opts {
					row := append(append([]PermParam(nil), prefix...), opt)
					next = append(next, row)
				}
			}
			combos = next
		}

		for _, combo := range combos {
			remapped = append(remapped, PermCall{
				PermID:   grant.PermID,
				PermName: grant.PermName,
				Params:   combo,
				Pos:      grant.Pos,
				RootIdx:  grant.RootIdx,
			})
		}
	}

	return remapped
}

func remapConsts(args []ssa.Value, params []*ssa.Parameter, knownConsts map[ssa.Value]constant.Value) map[ssa.Value]constant.Value {
	var calleeConsts map[ssa.Value]constant.Value
	for i, arg := range args {
		if i >= len(params) {
			break
		}
		if c := evalConst(arg, knownConsts); c != nil {
			if calleeConsts == nil {
				calleeConsts = make(map[ssa.Value]constant.Value)
			}
			calleeConsts[params[i]] = c
		}
	}
	return calleeConsts
}

func reachableSuccs(block *ssa.BasicBlock, knownConsts map[ssa.Value]constant.Value) []*ssa.BasicBlock {
	if len(block.Instrs) == 0 {
		return block.Succs
	}
	if ifInstr, ok := block.Instrs[len(block.Instrs)-1].(*ssa.If); ok {
		if c := evalConst(ifInstr.Cond, knownConsts); c != nil && c.Kind() == constant.Bool {
			if constant.BoolVal(c) {
				return []*ssa.BasicBlock{block.Succs[0]}
			}
			return []*ssa.BasicBlock{block.Succs[1]}
		}
	}
	return block.Succs
}

func evalConst(v ssa.Value, knownConsts map[ssa.Value]constant.Value) constant.Value {
	if c, ok := v.(*ssa.Const); ok && c.Value != nil {
		return c.Value
	}
	if knownConsts != nil {
		if c, ok := knownConsts[v]; ok {
			return c
		}
	}
	return nil
}

func evalConcreteType(v ssa.Value, knownTypes map[ssa.Value]types.Type) types.Type {
	if mi, ok := v.(*ssa.MakeInterface); ok {
		return mi.X.Type()
	}
	if knownTypes != nil {
		if t, ok := knownTypes[v]; ok {
			return t
		}
	}
	return nil
}

func remapTypes(args []ssa.Value, params []*ssa.Parameter, knownTypes map[ssa.Value]types.Type) map[ssa.Value]types.Type {
	var calleeTypes map[ssa.Value]types.Type
	for i, arg := range args {
		if i >= len(params) {
			break
		}
		if t := evalConcreteType(arg, knownTypes); t != nil {
			if calleeTypes == nil {
				calleeTypes = make(map[ssa.Value]types.Type)
			}
			calleeTypes[params[i]] = t
		}
	}
	return calleeTypes
}
