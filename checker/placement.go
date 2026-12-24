package checker

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/packages"
)

// Violation represents a single permission, placement, or external-library error with full source range and optional quick-fix suggestion.
type Violation struct {
	Position   token.Position
	End        token.Position
	Func       string
	Message    string
	CallStack  []string
	Allowed    []string
	Missing    string
	Suggestion string
	InsertPos  token.Position
	InsertText string
	Warning    bool
}

func (v Violation) String() string {
	return fmt.Sprintf("%s: %s", v.Position, v.Message)
}

// CheckPlacement verifies that pgo.Allow and pgo.AllowLib only appear at the start of a function body, pgo.Uses only appears at the start of a function body or branch block, and pgo.Enter/pgo.Exit are never deferred or spawned with go.
func CheckPlacement(pkgs []*packages.Package) []Violation {
	var violations []Violation

	for _, pkg := range pkgs {
		if pkg == nil || pkg.TypesInfo == nil {
			continue
		}
		for _, file := range pkg.Syntax {
			valid := collectValidPgoCalls(file, pkg.TypesInfo)
			violations = append(violations, findInvalidPgoCalls(pkg.Fset, file, pkg.TypesInfo, valid)...)
		}
	}

	return violations
}

// collectValidPgoCalls marks every pgo.Allow, pgo.AllowLib, and pgo.Uses call that appears in a valid leading position.
func collectValidPgoCalls(file *ast.File, info *types.Info) map[*ast.CallExpr]bool {
	valid := make(map[*ast.CallExpr]bool)

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncDecl:
			if node.Body != nil {
				markLeading(info, node.Body.List, true, valid)
			}
		case *ast.FuncLit:
			if node.Body != nil {
				markLeading(info, node.Body.List, true, valid)
			}
		case *ast.BlockStmt:
			markLeading(info, node.List, false, valid)
		case *ast.CaseClause:
			markLeading(info, node.Body, false, valid)
		case *ast.CommClause:
			markLeading(info, node.Body, false, valid)
		}
		return true
	})

	return valid
}

// markLeading marks consecutive leading pgo calls in stmts as valid; Allow and AllowLib are only valid when isFuncTop is true.
func markLeading(info *types.Info, stmts []ast.Stmt, isFuncTop bool, valid map[*ast.CallExpr]bool) {
	for _, stmt := range stmts {
		exprStmt, ok := stmt.(*ast.ExprStmt)
		if !ok {
			return
		}
		call, ok := exprStmt.X.(*ast.CallExpr)
		if !ok {
			return
		}
		switch pgoCallKind(info, call) {
		case "Allow", "AllowLib":
			if isFuncTop {
				valid[call] = true
			}
		case "Uses":
			valid[call] = true
		default:
			return
		}
	}
}

func findInvalidPgoCalls(fset *token.FileSet, file *ast.File, info *types.Info, valid map[*ast.CallExpr]bool) []Violation {
	var violations []Violation

	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			return true
		}

		switch node := n.(type) {
		case *ast.FuncDecl:
			if node.Body == nil {
				return false
			}
			violations = append(violations, findInvalidInBlock(fset, node.Body, info, valid, node.Name.Name)...)
			return false
		case *ast.FuncLit:
			if node.Body != nil {
				violations = append(violations, findInvalidInBlock(fset, node.Body, info, valid, "func")...)
			}
			return false
		case *ast.CallExpr:
			if v, bad := checkCallValid(fset, node, info, valid, ""); bad {
				violations = append(violations, v)
			}
		}
		return true
	})

	return violations
}

func findInvalidInBlock(fset *token.FileSet, body *ast.BlockStmt, info *types.Info, valid map[*ast.CallExpr]bool, funcName string) []Violation {
	var violations []Violation
	ast.Inspect(body, func(n ast.Node) bool {
		if n == body {
			return true
		}
		switch node := n.(type) {
		case *ast.FuncLit:
			if node.Body != nil {
				violations = append(violations, findInvalidInBlock(fset, node.Body, info, valid, "func")...)
			}
			return false
		case *ast.DeferStmt:
			if kind := pgoCallKind(info, node.Call); kind != "" {
				violations = append(violations, Violation{
					Position: fset.Position(node.Pos()),
					End:      fset.Position(node.End()),
					Func:     funcName,
					Message:  fmt.Sprintf("pgo.%s cannot be used in a defer statement", kind),
				})
				return false
			}
		case *ast.GoStmt:
			if kind := pgoCallKind(info, node.Call); kind != "" {
				violations = append(violations, Violation{
					Position: fset.Position(node.Pos()),
					End:      fset.Position(node.End()),
					Func:     funcName,
					Message:  fmt.Sprintf("pgo.%s cannot be used in a go statement", kind),
				})
				return false
			}
		case *ast.CallExpr:
			if v, bad := checkCallValid(fset, node, info, valid, funcName); bad {
				violations = append(violations, v)
			}
		}
		return true
	})
	return violations
}

func checkCallValid(fset *token.FileSet, call *ast.CallExpr, info *types.Info, valid map[*ast.CallExpr]bool, funcName string) (Violation, bool) {
	kind := pgoCallKind(info, call)
	if kind == "" || kind == "Enter" || kind == "Exit" || valid[call] {
		return Violation{}, false
	}

	var msg string
	switch kind {
	case "Allow":
		msg = "pgo.Allow is only allowed at the start of a function"
	case "AllowLib":
		msg = "pgo.AllowLib is only allowed at the start of a function"
	case "Uses":
		msg = "pgo.Uses must be placed at the start of a function or branch"
	}
	return Violation{
		Position: fset.Position(call.Pos()),
		End:      fset.Position(call.End()),
		Func:     funcName,
		Message:  msg,
	}, true
}

// pgoCallKind returns the pgo function name if call invokes Allow, AllowLib, Uses, Enter, or Exit (including via dot imports).
func pgoCallKind(info *types.Info, call *ast.CallExpr) string {
	if call == nil {
		return ""
	}

	var ident *ast.Ident
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		ident = fun.Sel
	case *ast.Ident:
		ident = fun
	default:
		return ""
	}

	obj, ok := info.Uses[ident].(*types.Func)
	if !ok || obj.Pkg() == nil || obj.Pkg().Path() != pgoPkgPath {
		return ""
	}
	switch obj.Name() {
	case "Allow", "AllowLib", "Uses", "Enter", "Exit":
		return obj.Name()
	}
	return ""
}
