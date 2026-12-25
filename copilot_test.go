package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// copilotBusinessBody and copilotFreeBody are the response shapes observed on
// 2026-12-24 on a Business seat and a Free account, with the identity replaced
// and the feature flags left out.
const copilotBusinessBody = `{
	"login": "ada-acme", "access_type_sku": "copilot_for_business_seat_quota", "copilot_plan": "business",
	"organization_login_list": ["acme-io"],
	"organization_list": [{"id": 1, "login": "acme-io", "name": "Acme"}],
	"quota_reset_date": "2027-01-01", "quota_reset_date_utc": "2027-01-01T00:00:00.000Z", "token_based_billing": true,
	"quota_snapshots": {
		"chat": {"overage_count": 0, "overage_permitted": false, "percent_remaining": 100.0, "quota_remaining": 0.0,
			"unlimited": true, "has_quota": true, "credits_used": 0, "remaining": 0, "entitlement": 0},
		"completions": {"overage_count": 0, "overage_permitted": false, "percent_remaining": 100.0, "quota_remaining": 0.0,
			"unlimited": true, "has_quota": true, "credits_used": 0, "remaining": 0, "entitlement": 0},
		"premium_interactions": {"overage_count": 0, "overage_permitted": true, "percent_remaining": 98.2, "quota_remaining": 14736.6,
			"unlimited": false, "has_quota": true, "credits_used": 279, "remaining": 14736, "entitlement": 15000}
	}
}`

const copilotFreeBody = `{
	"login": "ada", "access_type_sku": "free_limited_copilot", "copilot_plan": "individual",
	"organization_login_list": [], "organization_list": [],
	"quota_reset_date": "2027-01-01", "quota_reset_date_utc": "2027-01-01T00:00:00.000Z", "token_based_billing": true,
	"quota_snapshots": {
		"chat": {"overage_count": 0, "percent_remaining": 100.0, "quota_remaining": 200.0,
			"unlimited": false, "has_quota": true, "credits_used": 0, "remaining": 200, "entitlement": 200},
		"completions": {"overage_count": 0, "percent_remaining": 99.9, "quota_remaining": 1998.0,
			"unlimited": false, "has_quota": true, "credits_used": 2, "remaining": 1998, "entitlement": 2000},
		"premium_interactions": {"overage_count": 0, "percent_remaining": 0.0, "quota_remaining": 0.0,
			"unlimited": false, "has_quota": false, "credits_used": 0, "remaining": 0, "entitlement": 0}
	}
}`

func serveCopilot(t *testing.T, handler http.HandlerFunc) func() (*UsageLimits, error) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return func() (*UsageLimits, error) {
		return fetchCopilotUsage(srv.URL, func() (string, error) { return "gh-token", nil })
	}
}

func parseCopilot(t *testing.T, body string) *UsageLimits {
	t.Helper()
	limits, err := serveCopilot(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(body)) })()
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
	return limits
}

func rowTexts(rows []usageRow) []string {
	texts := make([]string, len(rows))
	for i, row := range rows {
		row.limit = &UsageLimit{Utilization: row.limit.Utilization} // leave out the countdown
		texts[i] = formatRow(row, false)
	}
	return texts
}

// Only a meter that can run out belongs in the menu. Unlimited ones arrive at
// 100% remaining, and a Free plan's premium meter at 0% remaining of nothing:
// listed, the second would be a red 100% on an account that has used nothing.
// The amount is on the entitlement's basis, so it agrees with the percentage;
// credits_used (279 here) would not.
func TestCopilotRows(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"business seat", copilotBusinessBody, []string{"AI Credits: 2% (263 of 15000)"}},
		{"free account", copilotFreeBody, []string{"Chat: 0% (0 of 200)", "Completions: 0% (2 of 2000)"}},
		{"used up, and billed past it", `{"token_based_billing": true, "quota_snapshots": {"premium_interactions":
			{"percent_remaining": 0, "quota_remaining": 0, "entitlement": "1500", "overage_count": 120}}}`,
			[]string{"AI Credits: 100% (1500 of 1500 and 120 over)"}},
		{"premium requests, and a meter added later", `{"quota_snapshots": {
			"agent_minutes": {"percent_remaining": 75, "quota_remaining": 30, "entitlement": 40},
			"premium_interactions": {"percent_remaining": 50, "quota_remaining": 150, "entitlement": 300}}}`,
			[]string{"Premium Requests: 50% (150 of 300)", "Agent minutes: 25% (10 of 40)"}},
		{"no meters", `{"quota_snapshots": null}`, []string{}},
	} {
		if got := rowTexts(usageRows(parseCopilot(t, tc.body))); !slices.Equal(got, tc.want) {
			t.Errorf("%s: rows = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Every meter empties when the month does, and says so.
func TestCopilotRowsCarryTheMonthlyReset(t *testing.T) {
	want := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, row := range usageRows(parseCopilot(t, copilotFreeBody)) {
		if !row.limit.ResetsAt.Equal(want) {
			t.Errorf("%s resets at %v, want %v", row.key, row.limit.ResetsAt, want)
		}
	}
}

// The menu names a Copilot group in the shape it names a Claude one. A
// personal plan reports "individual" for Free and for Pro alike, and calling a
// Free account Pro would explain its limits wrongly.
func TestCopilotAccountName(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{copilotBusinessBody, "ada-acme · Acme (Copilot Business)"},
		{copilotFreeBody, "ada · Personal (Copilot Free)"},
		{`{"login": "ada", "copilot_plan": "individual"}`, "ada · Personal (Copilot Pro)"},
		{`{"login": "ada", "copilot_plan": "individual_pro"}`, "ada · Personal (Copilot Pro+)"},
		{`{"login": "ada", "copilot_plan": "enterprise", "organization_list": [{"login": "acme-io"}]}`, "ada · acme-io (Copilot Enterprise)"},
		{`{"login": "ada", "copilot_plan": "something_new"}`, "ada (Copilot)"},
	} {
		if got := parseCopilot(t, tc.body).Copilot.account().name(); got != tc.want {
			t.Errorf("name = %q, want %q", got, tc.want)
		}
	}
}

// The token goes out as gh gave it, under this monitor's own name. GitHub
// reports a used-up hourly allowance as 403; read as any other failure it
// would turn the menu bar to "Error" on an account that is fine.
func TestFetchCopilotUsageStatuses(t *testing.T) {
	fetch := serveCopilot(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer gh-token" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("User-Agent"); !strings.HasPrefix(got, "claude-monitor-lite/") {
			t.Errorf("User-Agent = %q", got)
		}
		w.Write([]byte(copilotFreeBody))
	})
	if _, err := fetch(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name              string
		status            int
		remaining         string
		auth, rateLimited bool
	}{
		{"revoked token", http.StatusUnauthorized, "59", true, false},
		{"hourly allowance used up", http.StatusForbidden, "0", false, true},
		{"refused", http.StatusForbidden, "4999", false, false},
		{"no Copilot", http.StatusNotFound, "4999", false, false},
	} {
		_, err := serveCopilot(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", tc.remaining)
			w.WriteHeader(tc.status)
		})()
		var rl *RateLimitError
		if err == nil || errors.Is(err, ErrAuthFailed) != tc.auth || errors.As(err, &rl) != tc.rateLimited {
			t.Errorf("%s: err = %v, want auth failure %v, rate limited %v", tc.name, err, tc.auth, tc.rateLimited)
		}
	}
}

// fakeGH puts a gh on the PATH that knows the active account and ada-acme.
func fakeGH(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
[ -n "$GH_CONFIG_DIR$XDG_CONFIG_HOME" ] && { echo "config dir leaked" >&2; exit 2; }
case "$*" in
"auth token --hostname github.com") echo active-token ;;
"auth token --hostname github.com --user ada-acme") echo acme-token ;;
*) echo "no oauth token found" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
}

// The token must be the one of the account asked for: gh's active account is
// a different one as soon as someone runs `gh auth switch`. A login that only
// the shell's own gh directory knows is refused, as the monitor started at
// login would not find it either.
func TestGHToken(t *testing.T) {
	fakeGH(t)
	t.Setenv("GH_CONFIG_DIR", "/Users/ada/.config/gh-work")
	t.Setenv("XDG_CONFIG_HOME", "/Users/ada/.xdg")

	cred, err := profile{copilot: "ada-acme"}.readCredential()
	if err != nil || cred.AccessToken != "acme-token" || cred.expired() {
		t.Errorf("readCredential = %+v, %v; want acme-token, unexpired", cred, err)
	}
	if token, err := ghToken(""); err != nil || token != "active-token" {
		t.Errorf("active account: token = %q, %v", token, err)
	}
	if _, err := ghToken("nobody"); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Errorf("unknown account: err = %v, want it to say how to log in", err)
	}
}

// A Copilot account sits in the same list as the Claude environments, so its
// entry must survive loading as written, and one that names no possible login
// — or would reach gh as an option — must be refused like any unusable entry.
func TestConfigCopilotProfiles(t *testing.T) {
	home := withTempHome(t)
	path := filepath.Join(home, ".claude-monitor-lite.json")

	saved := Config{Profiles: []string{"", "copilot:ada-acme"}, MenuBarIndicator: Indicator{Dir: "copilot:ada-acme", Key: copilotPremium}}
	if err := SaveConfig(saved); err != nil {
		t.Fatal(err)
	}
	config := mustLoad(t)
	if !slices.Equal(config.Profiles, saved.Profiles) || config.MenuBarIndicator != saved.MenuBarIndicator {
		t.Errorf("loaded %+v, want %+v", config, saved)
	}
	if got := config.profiles(); got[1] != (profile{copilot: "ada-acme"}) || got[0] != (profile{}) {
		t.Errorf("profiles() = %+v", got)
	}

	for _, entry := range []string{"copilot:", "copilot:--help", "copilot:a b", "copilot"} {
		data, _ := json.Marshal(Config{Profiles: []string{entry}})
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(); err == nil {
			t.Errorf("profile %q: loaded without error, want it refused", entry)
		}
	}
}

func TestCopilotArg(t *testing.T) {
	for _, tc := range []struct {
		arg, login string
		ok         bool
	}{
		{"copilot", "", true},
		{"copilot:ada", "ada", true},
		{"./copilot", "", false}, // a directory of that name stays reachable
		{"~/.claude-work", "", false},
	} {
		login, ok := copilotArg([]string{tc.arg})
		if ok != tc.ok || (ok && login != tc.login) {
			t.Errorf("copilotArg(%q) = %q, %v, want %q, %v", tc.arg, login, ok, tc.login, tc.ok)
		}
	}
}

// remove takes an account off the list for good, so a plain "copilot" may only
// pick one when there is no other it could mean.
func TestWatchedCopilot(t *testing.T) {
	ada, acme := profile{copilot: "ada"}, profile{copilot: "ada-acme"}
	claude := newProfile("")
	for _, tc := range []struct {
		name     string
		profiles []profile
		login    string
		want     profile
		ok       bool
	}{
		{"the only one", []profile{claude, acme}, "", acme, true},
		{"one of two, unnamed", []profile{ada, acme}, "", profile{}, false},
		{"one of two, named", []profile{ada, acme}, "Ada", ada, true},
		{"none watched", []profile{claude}, "", profile{}, false},
	} {
		if got, ok := watchedCopilot(tc.profiles, tc.login); got != tc.want || ok != tc.ok {
			t.Errorf("%s: got %+v, %v, want %+v, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

// The status command runs in another process and knows a Copilot account only
// through the cache, which must therefore bring back both its name and its
// rows — from a file of its own.
func TestCopilotCache(t *testing.T) {
	home := withTempHome(t)
	p := profile{copilot: "ada-acme"}
	if got := p.readAccount().name(); got != "ada-acme (Copilot)" {
		t.Errorf("name before the first fetch = %q", got)
	}

	limits := parseCopilot(t, copilotBusinessBody)
	data, err := json.Marshal(limits)
	if err != nil {
		t.Fatal(err)
	}
	path := p.file(".usage.json")
	if want := filepath.Join(home, ".claude-monitor-lite.copilot-ada-acme.usage.json"); path != want {
		t.Errorf("cache file = %q, want %q", path, want)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}

	if got, want := p.readAccount().name(), "ada-acme · Acme (Copilot Business)"; got != want {
		t.Errorf("name from the cache = %q, want %q", got, want)
	}
	var cached UsageLimits
	if err := json.Unmarshal(data, &cached); err != nil {
		t.Fatal(err)
	}
	if got, want := rowTexts(usageRows(&cached)), rowTexts(usageRows(limits)); !slices.Equal(got, want) {
		t.Errorf("rows from the cache = %q, want %q", got, want)
	}
}

// A Copilot row can be pinned to the menu bar like any other, and its login
// trouble is fixed in gh, not in Claude Code.
func TestCopilotInMenuBar(t *testing.T) {
	origMonitors, origConfig := monitors, appConfig
	t.Cleanup(func() { monitors, appConfig = origMonitors, origConfig })

	limits := parseCopilot(t, copilotBusinessBody)
	limits.Copilot.ResetsAt = time.Time{}
	seat := &monitor{profile: profile{copilot: "ada-acme"}, limits: limits}
	monitors = []*monitor{{profile: newProfile(""), limits: oneRow}, seat}
	appConfig.MenuBarIndicator = Indicator{Dir: "copilot:ada-acme", Key: copilotPremium}

	target, head, ok := headline()
	if got := target.barTitle(head, ok); target != seat || got != "🟢 2%" {
		t.Errorf("menu bar = %q from %+v, want the Copilot reading", got, target.profile)
	}
	seat.failure, seat.limits = failAuth, nil
	if got := seat.statusText(time.Now()); !strings.Contains(got, "gh auth login") {
		t.Errorf("statusText = %q, want it to name gh auth login", got)
	}
}

// A monthly limit is weeks from its reset for most of the month; the 5-hour
// and weekly ones keep the hours they have always shown.
func TestFormatCountdown(t *testing.T) {
	for _, tc := range []struct {
		hours, minutes int
		gap, want      string
	}{
		{4, 30, "", "4h30m"},
		{168, 0, " ", "168h 0m"},
		{169, 10, " ", "7d 1h"},
		{743, 59, "", "30d23h"},
	} {
		if got := formatCountdown(tc.hours, tc.minutes, tc.gap); got != tc.want {
			t.Errorf("formatCountdown(%d, %d) = %q, want %q", tc.hours, tc.minutes, got, tc.want)
		}
	}
}
