package main

// jfaaccount_test.go drives jfa-account's required flags and the Jellyfin account
// step it runs: it signs in as the Person account on a fresh box, creates the
// automation account the wiring Job uses, or puts the Secret's password back on a
// migrated server's account.

import (
	"context"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/apps"
	"github.com/swizzin/s5n/internal/jfaconf"
)

func TestJfaAccountRequiresItsFlags(t *testing.T) {
	err := runJfaAccount(nil)
	if err == nil {
		t.Fatal("jfa-account accepted a run with none of its required flags")
	}
	for _, want := range []string{"--jellyfin-url", "--jellyfin-password-file", "--person-user", "--person-password-file"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %s: %v", want, err)
		}
	}
}

// fakeJellyfin is the account API jfa-account needs, without a server.
type fakeJellyfin struct {
	users    map[string]apps.User
	password map[string]string
	admin    map[string]bool
	token    string
}

func newFake(users ...string) *fakeJellyfin {
	f := &fakeJellyfin{users: map[string]apps.User{}, password: map[string]string{}, admin: map[string]bool{}}
	for _, name := range users {
		f.users[name] = apps.User{ID: "id-" + name, Name: name}
	}
	return f
}

func (f *fakeJellyfin) AuthenticateByName(_ context.Context, username, password string) (string, error) {
	if f.password[username] != password || password == "" {
		return "", &apps.LoginRejectedError{App: "jellyfin", Username: username}
	}
	return "token-" + username, nil
}

func (f *fakeJellyfin) SetToken(token string) { f.token = token }
func (f *fakeJellyfin) HasToken() bool        { return f.token != "" }

func (f *fakeJellyfin) FindUser(_ context.Context, name string) (apps.User, bool, error) {
	u, ok := f.users[name]
	return u, ok, nil
}

func (f *fakeJellyfin) CreateUser(_ context.Context, name, password string) (apps.User, error) {
	u := apps.User{ID: "id-" + name, Name: name}
	f.users[name] = u
	f.password[name] = password
	return u, nil
}

func (f *fakeJellyfin) SetPassword(_ context.Context, id, password string) error {
	for name, u := range f.users {
		if u.ID == id {
			f.password[name] = password
		}
	}
	return nil
}

func (f *fakeJellyfin) SetAdministrator(_ context.Context, id string) (apps.Change, error) {
	for name, u := range f.users {
		if u.ID == id {
			if f.admin[name] {
				return apps.Unchanged, nil
			}
			f.admin[name] = true
		}
	}
	return apps.Updated, nil
}

// A fresh box has no automation account yet: the seeder signs in as the person the
// wizard made, creates it, and gives it the release Secret's password.
func TestEnsureAccountCreatesTheMissingAutomationAccount(t *testing.T) {
	f := newFake("example")
	f.password["example"] = "person-password"
	change, err := jfaconf.EnsureAccount(context.Background(), f, jfaconf.Account{
		User: "s5n", Password: "boxpassword1", PersonUser: "example", PersonPassword: "person-password",
	})
	if err != nil {
		t.Fatalf("EnsureAccount: %v", err)
	}
	if change != apps.Created {
		t.Errorf("change = %v, want Created", change)
	}
	if f.password["s5n"] != "boxpassword1" {
		t.Errorf("the automation account's password is %q", f.password["s5n"])
	}
	if !f.admin["s5n"] {
		t.Error("the automation account is not an administrator: it could not create users")
	}
	if f.token != "token-s5n" {
		t.Errorf("the seeder left the session as %q, want the automation account's", f.token)
	}
}

// An existing box has the account already: one sign-in, nothing written.
func TestEnsureAccountUsesTheAccountTheJobMade(t *testing.T) {
	f := newFake("example", "s5n")
	f.password["example"] = "person-password"
	f.password["s5n"] = "boxpassword1"
	f.admin["s5n"] = true
	change, err := jfaconf.EnsureAccount(context.Background(), f, jfaconf.Account{
		User: "s5n", Password: "boxpassword1", PersonUser: "example", PersonPassword: "person-password",
	})
	if err != nil {
		t.Fatalf("EnsureAccount: %v", err)
	}
	if change != apps.Unchanged {
		t.Errorf("change = %v, want Unchanged", change)
	}
	if f.token != "token-s5n" {
		t.Errorf("the seeder signed in as %q, want the automation account", f.token)
	}
}

// A migrated server keeps its own password for the automation account: the person
// signs in as an administrator, and the Secret's password goes back on the account.
func TestEnsureAccountPutsTheSecretsPasswordBack(t *testing.T) {
	f := newFake("example", "s5n")
	f.password["example"] = "person-password"
	f.password["s5n"] = "the-source-password"
	change, err := jfaconf.EnsureAccount(context.Background(), f, jfaconf.Account{
		User: "s5n", Password: "boxpassword1", PersonUser: "example", PersonPassword: "person-password",
	})
	if err != nil {
		t.Fatalf("EnsureAccount: %v", err)
	}
	if change != apps.Updated {
		t.Errorf("change = %v, want Updated", change)
	}
	if f.password["s5n"] != "boxpassword1" {
		t.Errorf("the automation account's password is %q, want the release Secret's", f.password["s5n"])
	}
	if f.token != "token-s5n" {
		t.Errorf("the seeder left the session as %q, want the automation account's", f.token)
	}
}

// Neither credential opens the server: the account is the one thing this seeder
// cannot invent, and it says so instead of writing a file jfa-go would crash on.
func TestEnsureAccountRefusesWhenNeitherSignsIn(t *testing.T) {
	f := newFake("example")
	f.password["example"] = "the-source-password"
	_, err := jfaconf.EnsureAccount(context.Background(), f, jfaconf.Account{
		User: "s5n", Password: "boxpassword1", PersonUser: "example", PersonPassword: "stale",
	})
	if err == nil {
		t.Fatal("EnsureAccount accepted a server neither credential opens")
	}
	for _, want := range []string{"s5n", "example", "jellyfin-box-password"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
}
