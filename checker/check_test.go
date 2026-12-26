package checker_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Liphium/pgo/checker"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

func checkSource(t *testing.T, src string) []checker.Violation {
	t.Helper()

	repoRoot, err := filepath.Abs("..")
	require.NoError(t, err)

	dir := t.TempDir()
	goMod := "module testpkg\n\ngo 1.27.4\n\nrequire github.com/Liphium/pgo v0.0.0\n\nreplace github.com/Liphium/pgo => " + repoRoot + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644))

	pkgs, err := packages.Load(&packages.Config{
		Mode: packages.LoadAllSyntax | packages.NeedModule,
		Dir:  dir,
		Env:  append(os.Environ(), "GOWORK=off"),
	}, ".")
	require.NoError(t, err)
	require.Len(t, pkgs, 1)
	require.Empty(t, pkgs[0].Errors, "test source failed to compile: %v", pkgs[0].Errors)

	violations := checker.CheckPlacement(pkgs)
	idx := checker.NewIndex()
	idx.UpdatePackages(pkgs)
	violations = append(violations, idx.CheckAll()...)
	return violations
}

func TestHierarchyAndParams(t *testing.T) {
	src := `package testpkg

import "github.com/Liphium/pgo"

var (
	PermGet    = pgo.Perm()
	PermUpdate = pgo.Perm(PermGet)
)

type UserId string

func get(u UserId) {
	pgo.Uses(PermGet, u)
}

func update(u UserId) {
	pgo.Uses(PermUpdate, u)
}

func ValidHierarchy(u UserId) {
	pgo.Allow(PermUpdate, u)
	get(u)
	update(u)
}

func ValidWildcard(u UserId) {
	pgo.Allow(PermGet)
	get(u)
}

func InvalidParam(u1, u2 UserId) {
	pgo.Allow(PermGet, u2)
	get(u1)
}
`
	violations := errorsOnly(checkSource(t, src))
	require.Len(t, violations, 1)
	assert.Equal(t, "InvalidParam", violations[0].Func)
	assert.Contains(t, violations[0].Message, "missing permission PermGet(u1)")
	assert.Equal(t, "pgo.Allow(PermGet, u1)", violations[0].Suggestion)
}

func TestDeadConstantBranches(t *testing.T) {
	src := `package testpkg

import "github.com/Liphium/pgo"

var (
	PermGet    = pgo.Perm()
	PermUpdate = pgo.Perm(PermGet)
)

func helper(write bool) {
	pgo.Uses(PermGet)
	if write {
		pgo.Uses(PermUpdate)
	}
}

func ReadOnly() {
	pgo.Allow(PermGet)
	helper(false)
}
`
	violations := checkSource(t, src)
	assert.Empty(t, violations)
}

func TestEnterExitBlocks(t *testing.T) {
	src := `package testpkg

import (
	"os"

	"github.com/Liphium/pgo"
)

var PermFS = pgo.Perm()

func ValidEnterExit() {
	pgo.Allow(PermFS)
	pgo.Enter(PermFS)
	_ = os.Getenv("HOME")
	pgo.Exit(PermFS)
}

func UnclosedEnter(cond bool) {
	pgo.Allow(PermFS)
	pgo.Enter(PermFS)
	if cond {
		return
	}
	pgo.Exit(PermFS)
}

func DeferredExit() {
	pgo.Allow(PermFS)
	pgo.Enter(PermFS)
	defer pgo.Exit(PermFS)
}
`
	violations := checkSource(t, src)
	var msgs []string
	for _, v := range violations {
		msgs = append(msgs, v.Func+": "+v.Message)
	}
	assert.True(t, containsSubstr(msgs, "UnclosedEnter: unclosed pgo.Enter"), "expected unclosed Enter violation, got %v", msgs)
	assert.True(t, containsSubstr(msgs, "DeferredExit: pgo.Exit cannot be used in a defer statement"), "expected defer Exit violation, got %v", msgs)
}

func TestExternalPackagesAndAllowLib(t *testing.T) {
	src := `package testpkg

import (
	"os"
	"strings"
	"time"

	"github.com/Liphium/pgo"
)

var PermRead = pgo.Perm()

func PureStdlibAllowed() {
	pgo.Allow(PermRead)
	_ = strings.TrimSpace(" hi ")
}

func ExternalDenied() {
	pgo.Allow(PermRead)
	_ = os.Getenv("SECRET")
}

func ExternalAllowedViaVariadicLib() {
	pgo.AllowLib("os", "time")
	_ = os.Getenv("SECRET")
	_ = time.Now()
}

func wrapperUses() {
	pgo.Uses(PermRead)
	_ = os.Getenv("SECRET")
}

func ExternalDeniedEvenWithUses() {
	pgo.Allow(PermRead)
	wrapperUses()
}

func ExternalDeniedEvenWithEnter() {
	pgo.Allow(PermRead)
	pgo.Enter(PermRead)
	_ = os.Getenv("SECRET")
	pgo.Exit(PermRead)
}

func ExistingAllowLibSuggestion() {
	pgo.AllowLib("time")
	_ = time.Now()
	_ = os.Getenv("SECRET")
}
`
	violations := errorsOnly(checkSource(t, src))
	byFunc := make(map[string]checker.Violation, len(violations))
	for _, v := range violations {
		byFunc[v.Func] = v
	}

	require.Len(t, violations, 4)

	v, ok := byFunc["ExternalDenied"]
	require.True(t, ok)
	assert.Contains(t, v.Message, `package "os" is not allowed`)
	assert.Equal(t, `pgo.AllowLib("os")`, v.Suggestion)
	assert.Empty(t, v.InsertText)

	v, ok = byFunc["ExternalDeniedEvenWithUses"]
	require.True(t, ok)
	assert.Contains(t, v.Message, `package "os" is not allowed`)

	v, ok = byFunc["ExternalDeniedEvenWithEnter"]
	require.True(t, ok)
	assert.Contains(t, v.Message, `package "os" is not allowed`)

	v, ok = byFunc["ExistingAllowLibSuggestion"]
	require.True(t, ok)
	assert.Contains(t, v.Message, `package "os" is not allowed`)
	assert.Equal(t, `pgo.AllowLib("os")`, v.Suggestion)
	assert.Equal(t, `, "os"`, v.InsertText)
	assert.Equal(t, 47, v.InsertPos.Line)
	assert.Equal(t, 21, v.InsertPos.Column)
}

func TestInternalPackageRequiresAllowLib(t *testing.T) {
	repoRoot, err := filepath.Abs("..")
	require.NoError(t, err)

	dir := t.TempDir()
	goMod := "module testmod\n\ngo 1.27.4\n\nrequire github.com/Liphium/pgo v0.0.0\n\nreplace github.com/Liphium/pgo => " + repoRoot + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "db"), 0o755))

	dbSrc := `package db

import "github.com/Liphium/pgo"

var PermRead = pgo.Perm()

func Get() {
	pgo.Uses(PermRead)
	helper()
}

func helper() {}
`
	mainSrc := `package testmod

import (
	"github.com/Liphium/pgo"
	"testmod/db"
)

func DeniedWithoutAllowLib() {
	pgo.Allow(db.PermRead)
	db.Get()
}

func AllowedWithAllowLib() {
	pgo.Allow(db.PermRead)
	pgo.AllowLib("testmod/db")
	db.Get()
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "db", "db.go"), []byte(dbSrc), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o644))

	pkgs, err := packages.Load(&packages.Config{
		Mode: packages.LoadAllSyntax | packages.NeedModule,
		Dir:  dir,
		Env:  append(os.Environ(), "GOWORK=off"),
	}, "./...")
	require.NoError(t, err)
	for _, p := range pkgs {
		require.Empty(t, p.Errors)
	}

	idx := checker.NewIndex()
	idx.UpdatePackages(pkgs)
	violations := idx.CheckAll()

	require.Len(t, violations, 1)
	assert.Equal(t, "DeniedWithoutAllowLib", violations[0].Func)
	assert.Contains(t, violations[0].Message, `package "testmod/db" is not allowed`)
	assert.Equal(t, `pgo.AllowLib("testmod/db")`, violations[0].Suggestion)
}

func TestInterfaceSupport(t *testing.T) {
	src := `package testpkg

import "github.com/Liphium/pgo"

var (
	PermGet    = pgo.Perm()
	PermDelete = pgo.Perm()
)

type Store interface {
	Fetch(id string)
}

type readStore struct{}

func (r *readStore) Fetch(id string) {
	pgo.Uses(PermGet, id)
}

type deleteStore struct{}

func (d *deleteStore) Fetch(id string) {
	pgo.Uses(PermDelete, id)
}

func ConcreteKnown(id string) {
	pgo.Allow(PermGet, id)
	var s Store = &readStore{}
	s.Fetch(id)
}

func InterfaceParam(s Store, id string) {
	pgo.Allow(PermGet, id)
	s.Fetch(id)
}
`
	violations := checkSource(t, src)
	require.Len(t, violations, 1)
	assert.Equal(t, "InterfaceParam", violations[0].Func)
	assert.Contains(t, violations[0].Message, "missing permission PermDelete")
}

func TestCrossModuleInterfaceSupport(t *testing.T) {
	repoRoot, err := filepath.Abs("..")
	require.NoError(t, err)

	base := t.TempDir()
	sharedDir := filepath.Join(base, "shared")
	helperDir := filepath.Join(base, "helper")
	require.NoError(t, os.MkdirAll(sharedDir, 0o755))
	require.NoError(t, os.MkdirAll(helperDir, 0o755))

	sharedMod := "module example.com/shared\n\ngo 1.27.4\n\nrequire github.com/Liphium/pgo v0.0.0\n\nreplace github.com/Liphium/pgo => " + repoRoot + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(sharedDir, "go.mod"), []byte(sharedMod), 0o644))

	sharedSrc := `package shared

import (
	"os"

	"github.com/Liphium/pgo"
)

var PermStorageRead = pgo.Perm()

type Storage interface {
	Get(key string) string
}

type BadgerStorage struct{}

func (b *BadgerStorage) Get(key string) string {
	pgo.AllowLib("os")
	pgo.Uses(PermStorageRead)
	return os.Getenv(key)
}
`
	require.NoError(t, os.WriteFile(filepath.Join(sharedDir, "storage.go"), []byte(sharedSrc), 0o644))

	helperMod := "module example.com/helper\n\ngo 1.27.4\n\nrequire (\n\tgithub.com/Liphium/pgo v0.0.0\n\texample.com/shared v0.0.0\n)\n\nreplace (\n\tgithub.com/Liphium/pgo => " + repoRoot + "\n\texample.com/shared => ../shared\n)\n"
	require.NoError(t, os.WriteFile(filepath.Join(helperDir, "go.mod"), []byte(helperMod), 0o644))

	helperSrc := `package helper

import (
	"example.com/shared"
	"github.com/Liphium/pgo"
)

type Syncer struct {
	storage shared.Storage
}

func (s *Syncer) MissingPerm(key string) string {
	pgo.AllowLib("example.com/shared")
	return s.storage.Get(key)
}

func (s *Syncer) WithPerm(key string) string {
	pgo.AllowLib("example.com/shared")
	pgo.Allow(shared.PermStorageRead)
	return s.storage.Get(key)
}
`
	require.NoError(t, os.WriteFile(filepath.Join(helperDir, "syncer.go"), []byte(helperSrc), 0o644))

	pkgs, err := packages.Load(&packages.Config{
		Mode: packages.LoadAllSyntax | packages.NeedModule,
		Dir:  helperDir,
		Env:  append(os.Environ(), "GOWORK=off"),
	}, "./...")
	require.NoError(t, err)
	for _, p := range pkgs {
		require.Empty(t, p.Errors)
	}

	idx := checker.NewIndex()
	idx.UpdatePackages(pkgs)
	violations := errorsOnly(idx.CheckAll())

	require.Len(t, violations, 1)
	assert.Equal(t, "MissingPerm", violations[0].Func)
	assert.Contains(t, violations[0].Message, "missing permission shared.PermStorageRead")
	assert.Equal(t, "pgo.Allow(shared.PermStorageRead)", violations[0].Suggestion)
}

func TestPlacementRules(t *testing.T) {
	src := `package testpkg

import "github.com/Liphium/pgo"

var PermGet = pgo.Perm()

func BadAllowAfterStmt() {
	x := 1
	_ = x
	pgo.Allow(PermGet)
}

func BadAllowInBranch(b bool) {
	if b {
		pgo.Allow(PermGet)
	}
}

func GoodUsesInBranch(b bool) {
	if b {
		pgo.Uses(PermGet)
	}
}
`
	violations := errorsOnly(checkSource(t, src))
	require.Len(t, violations, 2)
	assert.Equal(t, "BadAllowAfterStmt", violations[0].Func)
	assert.Equal(t, "BadAllowInBranch", violations[1].Func)
}

func TestUnnecessaryPermissions(t *testing.T) {
	src := `package testpkg

import (
	"os"

	"github.com/Liphium/pgo"
)

var (
	PermGet    = pgo.Perm()
	PermUpdate = pgo.Perm()
)

func get() {
	pgo.Uses(PermGet)
}

func ExtraPermsAndLib() {
	pgo.Allow(PermGet, PermUpdate)
	pgo.AllowLib("os", "time")
	get()
	_ = os.Getenv("HOME")
}
`
	violations := checkSource(t, src)
	require.Len(t, violations, 2)
	var msgs []string
	for _, v := range violations {
		assert.True(t, v.Warning)
		msgs = append(msgs, v.Message)
	}
	assert.Contains(t, msgs, "unnecessary permission PermUpdate")
	assert.Contains(t, msgs, `unnecessary pgo.AllowLib("time")`)
}

func TestAllowLibStillEnforcesPermissions(t *testing.T) {
	src := `package testpkg

import (
	"os"

	"github.com/Liphium/pgo"
)

var (
	PermDownload = pgo.Perm()
	PermOther    = pgo.Perm()
)

func Other() {
	pgo.Uses(PermOther)
}

func Download() {
	pgo.Uses(PermDownload)
	pgo.AllowLib("os")
	_ = os.Getenv("URL")
}

func DownloadCallsOther() {
	pgo.Uses(PermDownload)
	pgo.AllowLib("os")
	_ = os.Getenv("URL")
	Other()
}

func CallerWithOnlyAllowLib() {
	pgo.AllowLib("os")
	Download()
}

func CallerMissingChildAllowLib() {
	pgo.Allow(PermDownload)
	Download()
}
`
	violations := errorsOnly(checkSource(t, src))
	require.Len(t, violations, 3)
	byFunc := make(map[string]checker.Violation, len(violations))
	for _, v := range violations {
		byFunc[v.Func] = v
	}
	assert.Contains(t, byFunc["DownloadCallsOther"].Message, "missing permission PermOther")
	assert.Contains(t, byFunc["CallerWithOnlyAllowLib"].Message, "missing permission PermDownload")
	assert.Contains(t, byFunc["CallerMissingChildAllowLib"].Message, `package "os" is not allowed`)
}

func TestAllowAndUsesOnSameFunction(t *testing.T) {
	src := `package testpkg

import "github.com/Liphium/pgo"

var (
	PermAuthRead      = pgo.Perm()
	PermAuthChallenge = pgo.Perm()
)

func readUser() {
	pgo.Uses(PermAuthRead)
}

func newChallenge() {
	pgo.Allow(PermAuthRead)
	pgo.Uses(PermAuthChallenge)
	readUser()
}

func CallerWithChallengePerm() {
	pgo.Allow(PermAuthChallenge)
	newChallenge()
}

func CallerWithInternalReadPerm() {
	pgo.Allow(PermAuthRead)
	newChallenge()
}
`
	violations := checkSource(t, src)
	var errs []checker.Violation
	var warns []checker.Violation
	for _, v := range violations {
		if v.Warning {
			warns = append(warns, v)
		} else {
			errs = append(errs, v)
		}
	}

	require.Len(t, errs, 1)
	assert.Equal(t, "CallerWithInternalReadPerm", errs[0].Func)
	assert.Contains(t, errs[0].Message, "missing permission PermAuthChallenge")

	require.Len(t, warns, 1)
	assert.Equal(t, "CallerWithInternalReadPerm", warns[0].Func)
	assert.Contains(t, warns[0].Message, "unnecessary permission PermAuthRead")
}

func errorsOnly(violations []checker.Violation) []checker.Violation {
	var out []checker.Violation
	for _, v := range violations {
		if !v.Warning {
			out = append(out, v)
		}
	}
	return out
}

func TestHelper(t *testing.T) {
	checker.Test(t)
}

func containsSubstr(items []string, sub string) bool {
	for _, s := range items {
		if len(s) >= len(sub) {
			for i := 0; i <= len(s)-len(sub); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}
	return false
}
