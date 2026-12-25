// copilot.go - GitHub Copilot accounts, watched next to the Claude ones.
//
// The login is the GitHub CLI's: gh hands out a token for any account it is
// logged in to. The Copilot CLI's own login cannot serve, because its Keychain
// item is readable by the copilot binary alone and anyone else asking puts a
// password dialog on the screen.
//
// The usage comes from the endpoint Copilot's own clients read. It is not a
// documented API; how its fields are read here follows VS Code
// (parseQuotas and getQuotaUsage in chatEntitlementService.ts).

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	copilotUsageURL = "https://api.github.com/copilot_internal/user"

	// copilotName is what add and remove take for a Copilot account, alone or
	// followed by ":<login>". The second form is also its key in the config.
	copilotName      = "copilot"
	copilotKeyPrefix = copilotName + ":"

	// The quota_snapshots this monitor knows by name.
	copilotPremium     = "premium_interactions"
	copilotChat        = "chat"
	copilotCompletions = "completions"
)

// githubLogin matches a GitHub user name, including the underscore in the ones
// an enterprise manages. It also keeps a config entry from being read by gh as
// an option.
var githubLogin = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// copilotUsage is the part of the Copilot response this monitor displays.
type copilotUsage struct {
	Login         string                `json:"login"`
	SKU           string                `json:"access_type_sku"`
	Plan          string                `json:"copilot_plan"`
	Organizations []copilotOrganization `json:"organization_list"`
	// TokenBasedBilling says the premium meter counts AI credits; without it
	// the account is still on the older premium requests.
	TokenBasedBilling bool                       `json:"token_based_billing"`
	ResetsAt          time.Time                  `json:"quota_reset_date_utc"`
	Quotas            map[string]copilotSnapshot `json:"quota_snapshots"`
}

type copilotOrganization struct {
	Login string `json:"login"`
	Name  string `json:"name"`
}

// copilotSnapshot is one meter. credits_used is left out on purpose: it is
// counted on another basis than the entitlement and disagrees with
// percent_remaining, where quota_remaining agrees.
type copilotSnapshot struct {
	Unlimited        bool        `json:"unlimited"`
	Entitlement      json.Number `json:"entitlement"` // VS Code types it as a string, the server sends a number
	Remaining        float64     `json:"quota_remaining"`
	PercentRemaining float64     `json:"percent_remaining"`
	OverageCount     float64     `json:"overage_count"`
}

// copilotRows lists the meters that can run out: premium usage first, as the
// one a paid plan is limited by. Unlimited meters have no percentage, and an
// entitlement of 0 is one the plan does not include.
func copilotRows(u *copilotUsage) []usageRow {
	order := []string{copilotPremium, copilotChat, copilotCompletions}
	for _, id := range slices.Sorted(maps.Keys(u.Quotas)) {
		if !slices.Contains(order, id) {
			order = append(order, id)
		}
	}
	var rows []usageRow
	for _, id := range order {
		quota, ok := u.Quotas[id]
		total, _ := quota.Entitlement.Float64()
		if !ok || quota.Unlimited || total <= 0 {
			continue
		}
		note := fmt.Sprintf("%.0f of %.0f", math.Max(0, total-quota.Remaining), total)
		if quota.OverageCount > 0 {
			note += fmt.Sprintf(" and %.0f over", quota.OverageCount)
		}
		rows = append(rows, usageRow{
			key:   id,
			label: u.quotaLabel(id),
			limit: &UsageLimit{Utilization: math.Max(0, 100-quota.PercentRemaining), ResetsAt: u.ResetsAt},
			note:  note,
		})
	}
	return rows
}

func (u *copilotUsage) quotaLabel(id string) string {
	if id != copilotPremium {
		return limitLabel(LimitEntry{Kind: id})
	}
	if u.TokenBasedBilling {
		return "AI Credits"
	}
	return "Premium Requests"
}

// account names the group after the GitHub login, the organization that gives
// out the seat, and the plan.
func (u *copilotUsage) account() account {
	a := account{DisplayName: u.Login, OrganizationType: "copilot_" + u.Plan, PlanDisplayName: u.planName()}
	if len(u.Organizations) > 0 {
		if a.OrganizationName = u.Organizations[0].Name; a.OrganizationName == "" {
			a.OrganizationName = u.Organizations[0].Login
		}
	}
	return a
}

// planName is GitHub's name for the plan. Free and Student are told apart by
// their SKU: both may report the plan "individual", which otherwise means Pro.
func (u *copilotUsage) planName() string {
	switch u.SKU {
	case "free_limited_copilot":
		return "Copilot Free"
	case "free_educational_quota":
		return "Copilot Student"
	}
	switch u.Plan {
	case "individual":
		return "Copilot Pro"
	case "individual_pro":
		return "Copilot Pro+"
	case "individual_max":
		return "Copilot Max"
	case "individual_edu":
		return "Copilot Student"
	case "business":
		return "Copilot Business"
	case "enterprise":
		return "Copilot Enterprise"
	}
	return "Copilot"
}

// copilotClient polls the usage of one Copilot account.
type copilotClient struct {
	url           string
	tokenProvider func() (string, error)
}

func (c *copilotClient) GetUsageLimits() (*UsageLimits, error) {
	var usage copilotUsage
	if err := getJSON(c.url, c.tokenProvider, nil, &usage); err != nil {
		return nil, err
	}
	return &UsageLimits{Copilot: &usage}, nil
}

// ghToken asks the GitHub CLI for the token of a github.com account, or of
// its active one for an empty login. gh finds a named account in the Keychain
// whichever of its config directories the account was added from.
func ghToken(login string) (string, error) {
	gh, err := findGH()
	if err != nil {
		return "", err
	}
	args := []string{"auth", "token", "--hostname", "github.com"}
	if login != "" {
		args = append(args, "--user", login)
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, gh, args...)
	// At login the monitor starts without the shell's environment. Leaving
	// these out here as well makes add fail on a login the monitor could not
	// find later, instead of accepting it.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "GH_CONFIG_DIR=") || strings.HasPrefix(v, "XDG_CONFIG_HOME=")
	})
	out, err := cmd.Output()
	if token := strings.TrimSpace(string(out)); err == nil && token != "" {
		return token, nil
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("%w: gh did not answer within %s", ErrTransient, requestTimeout)
	}
	if login == "" {
		return "", errors.New("the GitHub CLI is not logged in to github.com — run: gh auth login")
	}
	return "", fmt.Errorf("the GitHub CLI has no github.com login for %s — check the spelling, capitals included, or run: gh auth login", login)
}

// findGH locates the GitHub CLI. A monitor started at login has only the
// system's PATH, which leaves out every place gh gets installed to.
func findGH() (string, error) {
	if path, err := exec.LookPath("gh"); err == nil {
		return path, nil
	}
	for _, path := range []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh", "/opt/local/bin/gh"} {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", errors.New("a Copilot account needs the GitHub CLI — install it with: brew install gh, then run: gh auth login")
}

// copilotArg reads an add or remove argument that names a Copilot account;
// login is empty for a plain "copilot".
func copilotArg(args []string) (login string, ok bool) {
	if len(args) != 1 {
		return "", false
	}
	if args[0] == copilotName {
		return "", true
	}
	return strings.CutPrefix(args[0], copilotKeyPrefix)
}

// resolveCopilot turns the account named to add into a profile by reading its
// usage once: that proves the account has Copilot, and says whose login gh's
// active account is.
func resolveCopilot(login string) (profile, error) {
	if login != "" && !githubLogin.MatchString(login) {
		return profile{}, fmt.Errorf("%q is not a GitHub user name", login)
	}
	token, err := ghToken(login)
	if err != nil {
		return profile{}, err
	}
	client := &copilotClient{url: copilotUsageURL, tokenProvider: func() (string, error) { return token, nil }}
	limits, err := client.GetUsageLimits()
	if err != nil {
		return profile{}, fmt.Errorf("cannot read Copilot usage: %w", err)
	}
	p := profile{copilot: limits.Copilot.Login}
	if !githubLogin.MatchString(p.copilot) {
		return profile{}, errors.New("cannot read Copilot usage: the answer names no account")
	}
	// GH_TOKEN can stand in for the active account, and is gone once the
	// monitor starts at login.
	_, err = p.readCredential()
	return p, err
}

// watchedCopilot finds the Copilot account named to remove among the watched
// ones. A plain "copilot" names the only one there is.
func watchedCopilot(profiles []profile, login string) (profile, bool) {
	var found []profile
	for _, p := range profiles {
		if p.copilot != "" && (login == "" || strings.EqualFold(p.copilot, login)) {
			found = append(found, p)
		}
	}
	if len(found) != 1 {
		return profile{}, false
	}
	return found[0], true
}
