package example

import (
	"github.com/Liphium/pgo"
)

func Route(user, user2 UserId) {
	pgo.Allow(PermGet, user2)

	// ...

	Get(user) // Error cause we don't have permission for user
}
