package example

import (
	"github.com/Liphium/pgo"
)

var (
	PermGet    = pgo.Perm()
	PermUpdate = pgo.Perm(PermGet)
)

type UserId struct {
	id string
}

func Update(user UserId) error {
	pgo.Uses(PermGet, user) // Use for the entire function

	// TODO: Get user

	// This function does not require PermUpdate because it is not actually ever entering a PermUpdate block
	if false {
		pgo.Enter(PermUpdate, user)
		// This will never be executed
		pgo.Exit(PermUpdate, user)
	}
	return nil
}

func Get(user UserId) error {
	pgo.Uses(PermGet, user)
	pgo.Uses(PermUpdate)
	return nil
}

func UsernameToUserId(username string) UserId {
	// In a real app do a query here
	return UserId{id: username}
}
