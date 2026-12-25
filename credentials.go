// credentials.go - Zero-paste auth by reusing Claude Code's existing login.
//
// We read the OAuth credential Claude Code stores after the user logs in and
// poll the same usage endpoint Claude Code uses. We never run our own login
// flow, never refresh the token, and never write to Claude Code's credential
// store.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"time"
)

const (
	// keychainServiceBase is the macOS Keychain item Claude Code stores its
	// credential under (see keychainService for the CLAUDE_CONFIG_DIR form).
	keychainServiceBase = "Claude Code-credentials"

	// keychainItemNotFound is security's exit code for errSecItemNotFound.
	keychainItemNotFound = 44

	// tokenRefreshLeeway is how far before expiry a token is treated as stale,
	// so a poll never races the expiry boundary.
	tokenRefreshLeeway = 2 * time.Minute
)

// OAuthCredential is the part of Claude Code's claudeAiOauth block we use.
type OAuthCredential struct {
	AccessToken string   `json:"accessToken"`
	ExpiresAt   int64    `json:"expiresAt"` // epoch milliseconds
	Scopes      []string `json:"scopes"`
}

// profileScope is the OAuth scope the usage endpoint requires. A claude.ai
// subscription login has it; an inference-only token does not.
const profileScope = "user:profile"

// expired reports whether the access token is within the refresh leeway of (or
// past) its expiry. An unknown expiry (0) is treated as usable; a 401 then
// triggers a re-read.
func (c *OAuthCredential) expired() bool {
	if c.ExpiresAt == 0 {
		return false
	}
	return time.Now().Add(tokenRefreshLeeway).After(time.UnixMilli(c.ExpiresAt))
}

// readCredential reads Claude Code's OAuth credential for this profile from
// the Keychain, where Claude Code keeps it. A missing credential means Claude
// Code is not logged in there.
//
// A Copilot account's token comes from the GitHub CLI and carries no expiry.
func (p profile) readCredential() (*OAuthCredential, error) {
	if p.copilot != "" {
		token, err := ghToken(p.copilot)
		if err != nil {
			return nil, err
		}
		return &OAuthCredential{AccessToken: token}, nil
	}
	out, err := exec.Command("security", "find-generic-password", "-s", p.keychainService(), "-w").Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); err != nil && (!ok || exit.ExitCode() != keychainItemNotFound) {
		// Only a missing item says anything about the login.
		return nil, fmt.Errorf("%w: reading the Keychain: %v", ErrTransient, err)
	}
	if err != nil {
		return nil, fmt.Errorf("no Claude Code login in Keychain item %q — log in to Claude Code first", p.keychainService())
	}
	return parseCredential(out)
}

func parseCredential(data []byte) (*OAuthCredential, error) {
	var f struct {
		ClaudeAiOauth *OAuthCredential `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse credential: %w", err)
	}
	if f.ClaudeAiOauth == nil || f.ClaudeAiOauth.AccessToken == "" {
		return nil, fmt.Errorf("not logged in to Claude Code with a Claude subscription — an API key or Console login has no plan limits to show")
	}
	// Without the profile scope the login cannot read plan usage; saying so
	// beats polling into a permission error.
	if !slices.Contains(f.ClaudeAiOauth.Scopes, profileScope) {
		return nil, fmt.Errorf("the Claude Code login lacks the %s scope, so it cannot read plan usage — log in to Claude Code with your Claude subscription", profileScope)
	}
	return f.ClaudeAiOauth, nil
}

// ErrTokenExpired is the transient failure of an environment Claude Code has
// not run in for a while: its access token ran out and nothing has renewed it.
var ErrTokenExpired = fmt.Errorf("%w: Claude Code's access token is expired; waiting for it to refresh", ErrTransient)

// token returns the profile's current access token. It is read anew for every
// poll and kept nowhere: Claude Code renews it in the background, and a /login
// can replace it with another account's, whose usage is then the one to show.
//
// For one that has expired we report ErrTokenExpired and wait. We never spend
// the refresh token: the OAuth server rotates refresh tokens on use, so
// refreshing here would consume Claude Code's grant and could force the user
// to sign back into Claude Code.
func (p profile) token() (string, error) {
	cred, err := p.readCredential()
	if err != nil {
		return "", err
	}
	if cred.expired() {
		return "", ErrTokenExpired
	}
	return cred.AccessToken, nil
}
