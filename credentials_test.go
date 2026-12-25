package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeKeychain puts a security command on the PATH that prints out and exits
// with code.
func fakeKeychain(t *testing.T, out string, code int) {
	t.Helper()
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\ncat <<'EOF'\n%s\nEOF\nexit %d\n", out, code)
	if err := os.WriteFile(filepath.Join(dir, "security"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
}

func login(token string, expires time.Time) string {
	return fmt.Sprintf(`{"claudeAiOauth":{"accessToken":%q,"expiresAt":%d,"scopes":["user:profile"]}}`, token, expires.UnixMilli())
}

// Every poll must use the login as it is now. Logging in to another account
// renames the group at once, so a token kept from before would show the old
// account's numbers under the new one's name.
func TestTokenFollowsTheLogin(t *testing.T) {
	inAnHour := time.Now().Add(time.Hour)
	for _, want := range []string{"first-account", "second-account"} {
		fakeKeychain(t, login(want, inAnHour), 0)
		if got, err := newProfile("").token(); err != nil || got != want {
			t.Errorf("token = %q, %v, want %q", got, err, want)
		}
	}
}

// An expired credential must NOT be refreshed by us — spending Claude Code's
// refresh grant could rotate its token and force the user to sign back into
// Claude Code. The menu tells this wait apart from an outage: it is the normal
// state of an environment Claude Code is not running in.
func TestTokenExpiredWaits(t *testing.T) {
	fakeKeychain(t, login("stale", time.Now().Add(-time.Hour)), 0)
	if _, err := newProfile("").token(); !errors.Is(err, ErrTokenExpired) || !errors.Is(err, ErrTransient) {
		t.Errorf("err = %v, want ErrTokenExpired, and transient", err)
	}
}

// Only a missing Keychain item means nobody is logged in. Any other failure to
// read it passes, and must not tell a logged-in user to log in again.
func TestKeychainFailures(t *testing.T) {
	fakeKeychain(t, "", keychainItemNotFound)
	if _, err := newProfile("").token(); err == nil || errors.Is(err, ErrTransient) {
		t.Errorf("no item: err = %v, want a lasting failure", err)
	}
	fakeKeychain(t, "", 36) // interaction not allowed: the Keychain is locked
	if _, err := newProfile("").token(); !errors.Is(err, ErrTransient) {
		t.Errorf("locked Keychain: err = %v, want a transient failure", err)
	}
}

// A CLAUDE_CONFIG_DIR environment must read its own Keychain item. Reading the
// plain item instead silently reports the default account's usage under the
// other environment's label. The hash follows Claude Code's own naming,
// checked against an item it created in a real Keychain.
func TestKeychainService(t *testing.T) {
	if got := newProfile("").keychainService(); got != keychainServiceBase {
		t.Errorf("default env: got %q, want plain %q", got, keychainServiceBase)
	}

	const want = "Claude Code-credentials-be865d75"
	for _, dir := range []string{
		"/Users/alice/.claude-work",
		"/Users/alice/.claude-work/",
		"/Users/alice/x/../.claude-work",
	} {
		if got := newProfile(dir).keychainService(); got != want {
			t.Errorf("config dir %q: got %q, want %q", dir, got, want)
		}
	}
}

// Only a Claude subscription login can read plan usage. Anything else must be
// turned away with a message that says why, instead of polling into a
// permission error and showing "Error" forever.
func TestParseCredentialRequiresSubscriptionLogin(t *testing.T) {
	cases := []struct {
		name    string
		blob    string
		wantErr string // "" for a usable credential
	}{
		{"subscription login", `{"claudeAiOauth":{"accessToken":"t","scopes":["user:inference","user:profile"]}}`, ""},
		{"inference-only token", `{"claudeAiOauth":{"accessToken":"t","scopes":["user:inference"]}}`, "user:profile"},
		{"no scopes at all", `{"claudeAiOauth":{"accessToken":"t"}}`, "user:profile"},
		{"API key or Console login: no subscription block", `{"mcpOAuth":{}}`, "Claude subscription"},
	}
	for _, tc := range cases {
		cred, err := parseCredential([]byte(tc.blob))
		switch {
		case tc.wantErr == "" && (err != nil || cred.AccessToken != "t"):
			t.Errorf("%s: got %+v, %v; want a usable credential", tc.name, cred, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: err = %v, want one mentioning %q", tc.name, err, tc.wantErr)
		}
	}
}
