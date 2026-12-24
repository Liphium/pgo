// pgo provides a permission system for Go that comes with a static checker. Super simple, but super powerful.
package pgo

type perm struct {
	parents []perm
}

func Perm(parents ...perm) perm {
	return perm{parents: parents}
}

func Uses(params ...any)  {} // Uses(PermGet, PermUpdate, userId)
func Enter(params ...any) {} // Enter(PermGet, PermUpdate, userId)
func Exit(p ...any)       {} // Exit(PermGet, PermUpdate, userId)

func Allow(params ...any)     {} // Allow(PermGet, PermUpdate, userId)
func AllowLib(libs ...string) {} // AllowLib("net/http", "os")
