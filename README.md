# pgo

> Note: This is an early prototype built with AI assistance and is not production-ready.

Static permission checker and language server for Go.

`pgo` lets you declare permissions on sensitive operations (`pgo.Uses`, `pgo.Enter`/`pgo.Exit`) and explicitly grant them at function boundaries (`pgo.Allow`, `pgo.AllowLib`). Everything is plain Go with zero runtime overhead — `github.com/Liphium/pgo` has zero external dependencies.

## Quick Example

```go
package example

import "github.com/Liphium/pgo"

var (
	PermGet    = pgo.Perm()
	PermUpdate = pgo.Perm(PermGet) // implies PermGet
)

func Get(user UserId) error {
	pgo.Uses(PermGet, user)
	return nil
}

func Route(user, user2 UserId) {
	pgo.Allow(PermGet, user2)

	Get(user) // error: missing permission PermGet(user)
}
```

### API

- `pgo.Perm(parents ...perm)` — defines a permission (optionally implying parent permissions).
- `pgo.Allow(params ...any)` — grants permissions at the start of a function (e.g. `pgo.Allow(PermGet, user)` or wildcard `pgo.Allow(PermGet)`).
- `pgo.AllowLib(lib string)` — allows calls to an external package at the start of a function (pure stdlib packages like `strings`, `slices`, `fmt`, `encoding/json` are always allowed).
- `pgo.Uses(params ...any)` — declares required permissions at the start of a function or branch; functions with `pgo.Uses` may call external packages.
- `pgo.Enter(params ...any)` / `pgo.Exit(params ...any)` — scoped permission block allowing external calls until closed by `pgo.Exit` on every branch.

## Install & Usage

```sh
go get github.com/Liphium/pgo
go install github.com/Liphium/pgo/checker/cmd/pgo@latest
```

```sh
# Check packages for permission violations (defaults to ./...)
pgo check ./...

# Start the language server over stdio
pgo lsp
```

## Zed Extension

The Zed extension lives in `extensions/zed` and runs `pgo lsp` alongside `gopls`, providing inline diagnostics and `Ctrl+.` quick fixes to insert missing `pgo.Allow(...)` declarations.

To test locally in Zed: **Extensions -> Install Dev Extension** -> select `extensions/zed`.
