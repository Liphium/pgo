package checker

import "golang.org/x/tools/go/ssa"

// PermGraph holds the permission hierarchy discovered from pgo.Perm(...) declarations, keyed by stable permission IDs so it survives incremental package reloads.
type PermGraph struct {
	parents map[string][]string
}

// ExtractPerms scans the init functions of the given SSA packages for package-level variables initialized with pgo.Perm(...).
func ExtractPerms(pkgs []*ssa.Package) *PermGraph {
	g := &PermGraph{
		parents: make(map[string][]string),
	}

	for _, pkg := range pkgs {
		if pkg == nil {
			continue
		}
		initFn := pkg.Func("init")
		if initFn == nil {
			continue
		}

		for _, block := range initFn.Blocks {
			for _, instr := range block.Instrs {
				store, ok := instr.(*ssa.Store)
				if !ok {
					continue
				}
				global, ok := store.Addr.(*ssa.Global)
				if !ok {
					continue
				}
				call, ok := store.Val.(*ssa.Call)
				if !ok || !isPgoCall(call, "Perm") {
					continue
				}

				var parentIDs []string
				if len(call.Call.Args) > 0 {
					if rawArgs, ok := unpackVariadicArgs(call.Call.Args[0]); ok {
						for _, arg := range rawArgs {
							if p := unwrapPermGlobal(arg); p != nil {
								parentIDs = append(parentIDs, permID(p))
							}
						}
					}
				}

				g.parents[permID(global)] = parentIDs
			}
		}
	}

	return g
}

// Parents returns the direct parent permission IDs of id.
func (g *PermGraph) Parents(id string) []string {
	return g.parents[id]
}

// Implies reports whether having granted satisfies required (either identical or required is an ancestor of granted).
func (g *PermGraph) Implies(granted, required string) bool {
	if granted == required {
		return true
	}

	visited := map[string]bool{granted: true}
	queue := []string{granted}

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]

		for _, parent := range g.parents[curr] {
			if parent == required {
				return true
			}
			if !visited[parent] {
				visited[parent] = true
				queue = append(queue, parent)
			}
		}
	}

	return false
}
