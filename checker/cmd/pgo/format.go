package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Liphium/pgo/checker"
	"github.com/charmbracelet/lipgloss"
)

var (
	styleError   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("9"))
	styleHeader  = lipgloss.NewStyle().Bold(true)
	styleLocation = lipgloss.NewStyle().Foreground(lipgloss.Color("12"))
	styleGutter  = lipgloss.NewStyle().Foreground(lipgloss.Color("12"))
	styleCaret   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("9"))
	styleHelp    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("10"))
	styleNote    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("14"))
	styleDim     = lipgloss.NewStyle().Faint(true)
)

func formatViolation(v checker.Violation) string {
	var b strings.Builder

	fmt.Fprintf(&b, "%s%s\n", styleError.Render("error"), styleHeader.Render(": "+v.Message))

	displayPath := relPath(v.Position.Filename)
	lineStr := fmt.Sprintf("%d", v.Position.Line)
	pad := strings.Repeat(" ", len(lineStr))

	fmt.Fprintf(&b, "%s %s %s:%d:%d", pad, styleLocation.Render("-->"), displayPath, v.Position.Line, v.Position.Column)
	if v.Func != "" {
		fmt.Fprintf(&b, " %s", styleDim.Render("(in "+v.Func+")"))
	}
	b.WriteByte('\n')

	if srcLine, ok := readSourceLine(v.Position.Filename, v.Position.Line); ok {
		fmt.Fprintf(&b, "%s %s\n", pad, styleGutter.Render("|"))
		fmt.Fprintf(&b, "%s %s %s\n", styleGutter.Render(lineStr), styleGutter.Render("|"), srcLine)

		startCol := max(1, v.Position.Column)
		spanLen := 1
		if v.End.IsValid() && v.End.Line == v.Position.Line && v.End.Column > v.Position.Column {
			spanLen = v.End.Column - v.Position.Column
		}

		// Preserve tabs in the prefix so the caret aligns accurately with the source line.
		var prefix strings.Builder
		for i := 0; i < startCol-1 && i < len(srcLine); i++ {
			if srcLine[i] == '\t' {
				prefix.WriteByte('\t')
			} else {
				prefix.WriteByte(' ')
			}
		}
		carets := strings.Repeat("^", spanLen)
		fmt.Fprintf(&b, "%s %s %s%s\n", pad, styleGutter.Render("|"), prefix.String(), styleCaret.Render(carets))
	}

	if len(v.Allowed) > 0 {
		fmt.Fprintf(&b, "%s %s %s: %s\n", pad, styleGutter.Render("="), styleNote.Render("allowed"), strings.Join(v.Allowed, ", "))
	}
	if v.Missing != "" {
		fmt.Fprintf(&b, "%s %s %s: %s\n", pad, styleGutter.Render("="), styleError.Render("missing"), v.Missing)
	}
	if v.Suggestion != "" {
		fmt.Fprintf(&b, "%s %s %s: add `%s` at the start of %s\n", pad, styleGutter.Render("="), styleHelp.Render("help"), v.Suggestion, v.Func)
	}

	return b.String()
}

func readSourceLine(filename string, lineNum int) (string, bool) {
	if filename == "" || lineNum <= 0 {
		return "", false
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return "", false
	}
	lines := strings.Split(string(data), "\n")
	if lineNum > len(lines) {
		return "", false
	}
	return strings.TrimRight(lines[lineNum-1], "\r"), true
}

func relPath(filename string) string {
	if filename == "" {
		return "<unknown>"
	}
	wd, err := os.Getwd()
	if err != nil {
		return filename
	}
	if rel, err := filepath.Rel(wd, filename); err == nil {
		return rel
	}
	return filename
}
