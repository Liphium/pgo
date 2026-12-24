# pgo

> Note: This is an early prototype built with AI assistance and is not production-ready.

Static permission checker and language server, to be sure your agents don't add side effects.

## Usage

1. Install the package:

```sh
go get github.com/Liphium/pgo@latest
```

2. Define permissions:

```go
var (
	PermGet    = pgo.Perm()
	PermUpdate = pgo.Perm(PermGet) // implies PermGet
)
```

3. Write your function like normal, and wrap the critical sections with permissions:

```go
func Get(user UserId) error {
	pgo.Uses(PermGet, user) // This wraps the entire function
	// ...
	return nil
}

func Update(user UserId, data any) error {

	// Same, but you might also just wanna use the blocks in case you have constants
	// blocking different branches. pgo can automatically skip those for checks.
	
	pgo.Enter(PermUpdate, user) // Open the block
	// ...
	pgo.Exit(PermUpdate, user) // Close the block
	
	return nil
}
```

4. Write the code:

```go
func ChangeUsername(user UserId, username string) {
	pgo.Allow(PermGet, user)
	
	Update(user, username) // error: missing permission
}

func GetOrCreate(user UserId) {
	pgo.Allow(PermUpdate, user)
	pgo.AllowLib("hello/world") // All external libs have to be allowed
	
	Get(user) // no error: PermUpdate implies PermGet

	// ...
}
```

On top of this, pgo also disallows external library calls. For all external libraries used, you need to specify `pgo.AllowLib`. We do this to make sure permissions are not just enforced, but also keep their promises to do nothing else. `pgo.AllowLib` makes this super easy.

### API

- `pgo.Perm(parents ...perm)` — defines a permission (optionally implying parent permissions).
- `pgo.Allow(params ...any)` — grants permissions at the start of a function (e.g. `pgo.Allow(PermGet, user)` or wildcard `pgo.Allow(PermGet)`).
- `pgo.AllowLib(libs ...string)` — allows calls to external package(s) at the start of a function (pure stdlib packages like `strings`, `slices`, `fmt`, `encoding/json` are always allowed).
- `pgo.Uses(params ...any)` — declares required permissions at the start of a function or branch; functions with `pgo.Uses` may call external packages.
- `pgo.Enter(params ...any)` / `pgo.Exit(params ...any)` — scoped permission block allowing external calls until closed by `pgo.Exit` on every branch.

## Integration

There are multiple ways to check your code with `pgo`. If you use it, you should probably get it into your tests and use our extension.

### CLI

```sh
go install github.com/Liphium/pgo/checker/cmd/pgo@latest
```

```sh
# Check packages for permission violations (defaults to ./...)
pgo check ./...

# Start the language server over stdio
pgo lsp
```

### Test integration

1. Install the checker package:

```sh
go get github.com/Liphium/pgo/checker@latest
```

2. Add a test to check all of the packages in your project:

```go
package main

import (
	"testing"

	"github.com/Liphium/pgo/checker"
)

func TestPermissions(t *testing.T) {
	checker.Test(t)
}
```

### Zed Extension

The Zed extension lives in `extensions/zed` and runs `pgo lsp` alongside `gopls`, providing inline diagnostics and `Ctrl+.` quick fixes to insert missing `pgo.Allow(...)` declarations.

To test locally in Zed: **Extensions -> Install Dev Extension** -> select `extensions/zed`.
