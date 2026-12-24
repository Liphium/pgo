package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPrintDocs(t *testing.T) {
	var buf bytes.Buffer
	printDocs(&buf)

	expected := "Installation: go get github.com/Liphium/pgo@latest\n\n" +
		"- `pgo.Perm(parents ...perm)` — defines a permission (optionally implying parent permissions).\n" +
		"- `pgo.Allow(params ...any)` — grants permissions at the start of a function (e.g. `pgo.Allow(PermGet, user)` or wildcard `pgo.Allow(PermGet)`).\n" +
		"- `pgo.AllowLib(libs ...string)` — allows calls to external package(s) at the start of a function (pure stdlib packages like `strings`, `slices`, `fmt`, `encoding/json` are always allowed).\n" +
		"- `pgo.Uses(params ...any)` — declares required permissions at the start of a function or branch (external package calls still require `pgo.AllowLib`).\n" +
		"- `pgo.Enter(params ...any)` / `pgo.Exit(params ...any)` — scoped permission block requiring matching `pgo.Exit` on every branch (external package calls still require `pgo.AllowLib`).\n"

	assert.Equal(t, expected, buf.String())
}
