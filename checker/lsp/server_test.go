package lsp

import (
	"go/token"
	"testing"

	"github.com/Liphium/pgo/checker"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildAddAllAction_NewAllowAndLibs(t *testing.T) {
	uri := "file:///tmp/app.go"
	insertPos := token.Position{Filename: "/tmp/app.go", Line: 8, Column: 1}
	violations := []checker.Violation{
		{Func: "Route", Suggestion: "pgo.Allow(PermGet, user)", InsertPos: insertPos},
		{Func: "Route", Suggestion: "pgo.Allow(PermUpdate, user)", InsertPos: insertPos},
		{Func: "Route", Missing: "os", Suggestion: `pgo.AllowLib("os")`, InsertPos: insertPos},
		{Func: "Route", Missing: "time", Suggestion: `pgo.AllowLib("time")`, InsertPos: insertPos},
		{Func: "Other", Suggestion: "pgo.Allow(PermOther)", InsertPos: insertPos},
	}

	action, ok := buildAddAllAction(uri, "Route", violations)
	require.True(t, ok)
	assert.Equal(t, "Add all missing permissions to Route", action["title"])

	changes := action["edit"].(map[string]any)["changes"].(map[string]any)
	edits := changes[uri].([]map[string]any)
	require.Len(t, edits, 1)
	assert.Equal(t, "\tpgo.Allow(PermGet, user)\n\tpgo.Allow(PermUpdate, user)\n\tpgo.AllowLib(\"os\", \"time\")\n", edits[0]["newText"])
}

func TestBuildAddAllAction_AppendToExistingAllowLib(t *testing.T) {
	uri := "file:///tmp/app.go"
	linePos := token.Position{Filename: "/tmp/app.go", Line: 8, Column: 1}
	libPos := token.Position{Filename: "/tmp/app.go", Line: 8, Column: 21}
	violations := []checker.Violation{
		{Func: "Route", Suggestion: "pgo.Allow(PermGet, user)", InsertPos: linePos},
		{Func: "Route", Missing: "os", Suggestion: `pgo.AllowLib("os")`, InsertPos: libPos, InsertText: `, "os"`},
		{Func: "Route", Missing: "time", Suggestion: `pgo.AllowLib("time")`, InsertPos: libPos, InsertText: `, "time"`},
	}

	action, ok := buildAddAllAction(uri, "Route", violations)
	require.True(t, ok)

	changes := action["edit"].(map[string]any)["changes"].(map[string]any)
	edits := changes[uri].([]map[string]any)
	require.Len(t, edits, 2)
	assert.Equal(t, `, "os", "time"`, edits[0]["newText"])
	assert.Equal(t, "\tpgo.Allow(PermGet, user)\n", edits[1]["newText"])
}

func TestBuildAddAllAction_SingleViolationSkipped(t *testing.T) {
	uri := "file:///tmp/app.go"
	insertPos := token.Position{Filename: "/tmp/app.go", Line: 8, Column: 1}
	violations := []checker.Violation{
		{Func: "Route", Suggestion: "pgo.Allow(PermGet, user)", InsertPos: insertPos},
	}

	_, ok := buildAddAllAction(uri, "Route", violations)
	assert.False(t, ok)
}
