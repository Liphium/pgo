package main

import (
	"fmt"
	"os"
	"runtime/debug"

	"github.com/Liphium/pgo/checker"
	"github.com/Liphium/pgo/checker/lsp"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/tools/go/packages"
)

func main() {
	if len(os.Args) < 2 {
		printHelp()
		return
	}

	switch os.Args[1] {
	case "check":
		runCheck(os.Args[2:])
	case "lsp":
		if err := lsp.Run(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "pgo lsp error: %v\n", err)
			os.Exit(1)
		}
	case "docs":
		printDocs()
	case "help", "-h", "--help":
		printHelp()
	case "version", "-v", "--version":
		fmt.Printf("pgo %s\n", buildVersion())
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		printHelp()
		os.Exit(1)
	}
}

func runCheck(patterns []string) {
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	pkgs, err := packages.Load(&packages.Config{
		Mode: packages.LoadAllSyntax | packages.NeedModule,
	}, patterns...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to load packages: %v\n", err)
		os.Exit(1)
	}

	hasPkgErr := false
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			fmt.Fprintf(os.Stderr, "error: %s: %v\n", p.PkgPath, e)
			hasPkgErr = true
		}
	})
	if hasPkgErr {
		os.Exit(1)
	}

	violations := checker.CheckPlacement(pkgs)
	idx := checker.NewIndex()
	idx.UpdatePackages(pkgs)
	violations = append(violations, idx.CheckAll()...)

	if len(violations) == 0 {
		okStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("10"))
		fmt.Println(okStyle.Render("ok") + " no permission violations found")
		return
	}

	for _, v := range violations {
		fmt.Println(formatViolation(v))
	}
	fmt.Fprintf(os.Stderr, "%s: found %d violation(s)\n", styleError.Render("failed"), len(violations))
	os.Exit(1)
}

func printHelp() {
	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	fmt.Printf("%s %s\n\n", title.Render("pgo"), buildVersion())
	fmt.Println("Static permission checker and language server for Go.")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  pgo check [packages...]   Check packages for permission violations (default: ./...)")
	fmt.Println("  pgo lsp                   Start the pgo language server over stdio")
	fmt.Println("  pgo docs                  Print pgo API documentation")
	fmt.Println("  pgo version               Print version information")
	fmt.Println("  pgo help                  Show this help message")
}

const docsText = `Installation:
  go get github.com/Liphium/pgo@latest

Check:
  pgo check ./... (or different package like with go test ./cmd for example, pgo check expects the same format)

Define permissions (package-level vars):
  var (
      PermGet    = pgo.Perm()
      PermUpdate = pgo.Perm(PermGet) // implies PermGet
  )

API:
  - pgo.Perm(parents ...perm)          Defines a permission; optionally implies parent permissions.
  - pgo.Uses(perm, scopes...)          Requires a permission at the start of a function or branch (scopes are optional values, e.g. userID).
  - pgo.Enter(perm, scopes...) /       Scoped permission block; every branch must reach a matching pgo.Exit.
    pgo.Exit(perm, scopes...)
  - pgo.Allow(perm, scopes...)         Grants a permission at the start of a function (omit scopes for wildcard, e.g. pgo.Allow(PermGet)).
  - pgo.AllowLib(importPaths...)       Allows calls to external packages at the start of a function using full import paths (e.g. "net/http", "github.com/foo/bar"). Pure stdlib packages (strings, slices, fmt, encoding/json, etc.) are always allowed.

Note: Functions using pgo.Uses or pgo.Enter/pgo.Exit still require pgo.AllowLib for external package calls.
`

func printDocs() {
	fmt.Print(docsText)
}

func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			return "dev-" + s.Value[:7]
		}
	}
	return "dev"
}
