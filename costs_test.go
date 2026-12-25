package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// The amounts must be what the API would bill. The first case is a run on
// 2026-12-24 that Claude Code itself priced at list price, at 0.2171956 USD;
// the others are the price list's exceptions.
func TestResponseCost(t *testing.T) {
	usage := func(in, out, read, write, write1h float64) tokenUsage {
		u := tokenUsage{Input: in, Output: out, CacheRead: read, CacheWrite: write}
		u.CacheCreation.OneHour = write1h
		return u
	}
	million := usage(1e6, 0, 0, 0, 0)
	fast, us, search := million, million, tokenUsage{}
	fast.Speed, us.InferenceGeo, search.ServerToolUse.WebSearches = "fast", "us", 3

	for _, tc := range []struct {
		name, model string
		usage       tokenUsage
		want        float64
	}{
		{"every kind of token", "claude-opus-5-6", usage(8, 663, 49793, 29342, 15745), 0.2171956},
		{"dated model ID", "claude-haiku-4-5-20251001", million, 1},
		{"model ID with a context size", "claude-opus-5-6[1m]", million, 4},
		{"fast mode", "claude-opus-5-6", fast, 8},
		{"US-only inference", "claude-opus-5-6", us, 4.4},
		{"web searches", "claude-opus-5-6", search, 0.03},
		{"Haiku 5.5, prompt at the threshold", "claude-haiku-5-5", usage(0, 1e6, 100_000, 0, 0), 0.501},
		{"Haiku 5.5, prompt over it through its cached part", "claude-haiku-5-5", usage(1, 1e6, 100_000, 0, 0), 2.5050005},
	} {
		if got, ok := responseCost(tc.model, tc.usage); !ok || !near(got, tc.want) {
			t.Errorf("%s: cost = %v, %v, want %v", tc.name, got, ok, tc.want)
		}
	}
	// A new model must not be billed as the older one its name starts with.
	if got, ok := responseCost("claude-opus-5-7", million); ok {
		t.Errorf("unlisted model: cost = %v, want no price", got)
	}
}

// response is a transcript line for a response with a million output tokens.
func response(id, model string, at time.Time) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":%q,"model":%q,"content":[],"usage":{"input_tokens":0,"output_tokens":1000000,"speed":"standard","inference_geo":"global"}}}`+"\n",
		at.UTC().Format(time.RFC3339Nano), id, model)
}

func testMeter(t *testing.T) (c *costMeter, write func(name, text string)) {
	t.Helper()
	c = newCostMeter(profile{dir: t.TempDir()}, t.Logf)
	return c, func(name, text string) {
		t.Helper()
		path := filepath.Join(c.dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
}

func total(t *testing.T, c *costMeter, now time.Time) float64 {
	t.Helper()
	if err := c.scan(now); err != nil {
		t.Fatal(err)
	}
	return c.amounts([]LimitEntry{{Kind: kindWeeklyAll, ResetsAt: now.Add(time.Minute)}})[kindWeeklyAll].USD
}

// Each response is billed once, however often the transcripts repeat it: on a
// line for each content block, and again in the file of a resumed session.
// Counting lines would overstate a real week almost threefold.
func TestScanCountsEachResponseOnce(t *testing.T) {
	now := time.Now()
	c, write := testMeter(t)
	first := response("msg_1", "claude-opus-5-6", now)
	write("project/a.jsonl", `{"type":"user","message":{"content":"\"type\":\"assistant\" \"usage\":"}}`+"\n"+first+first)
	write("project/b.jsonl", first+response("msg_2", "claude-opus-5-6", now))
	write("project/a/subagents/agent-1.jsonl", response("msg_3", "claude-sonnet-5-6", now))
	write("project/a/tool-results/x.txt", response("msg_4", "claude-opus-5-6", now))
	// Claude Code's own error messages look like responses without tokens.
	write("project/a.jsonl", strings.Replace(response("e1", "<synthetic>", now), "1000000", "0", 1))

	if got := total(t, c, now); !near(got, 20+20+10) {
		t.Errorf("total = %v, want 50", got)
	}
	if len(c.unpriced) != 0 {
		t.Errorf("unpriced = %v, want none", c.unpriced)
	}
}

// Later scans read only what was added. A line caught half-written must be
// counted once it is whole, neither lost nor counted twice.
func TestScanFollowsGrowingTranscripts(t *testing.T) {
	now := time.Now()
	c, write := testMeter(t)
	line := response("msg_2", "claude-opus-5-6", now)
	write("p/a.jsonl", response("msg_1", "claude-opus-5-6", now)+line[:40])
	if got := total(t, c, now); !near(got, 20) {
		t.Errorf("with half a line: total = %v, want 20", got)
	}
	write("p/a.jsonl", line[40:])
	if got := total(t, c, now); !near(got, 40) {
		t.Errorf("once it is whole: total = %v, want 40", got)
	}

	// A week later the same responses are out of every window.
	if got := total(t, c, now.Add(weeklyWindow+time.Hour)); got != 0 || len(c.responses) != 0 {
		t.Errorf("a week later: total = %v with %d responses kept, want none", got, len(c.responses))
	}
}

// Each amount covers exactly the window and the model its percentage does, or
// the two numbers on a row would not describe the same usage.
func TestAmountsMatchTheirLimit(t *testing.T) {
	now := time.Now()
	c, write := testMeter(t)
	write("p/a.jsonl", response("old", "claude-opus-5-6", now.Add(-3*24*time.Hour))+
		response("today", "claude-opus-5-6", now.Add(-6*time.Hour))+
		response("now", "claude-fable-5-2", now.Add(-time.Hour))+
		response("new-model", "claude-next-6", now.Add(-time.Hour)))
	if err := c.scan(now); err != nil {
		t.Fatal(err)
	}

	model := func(name string) *LimitScope { return &LimitScope{Model: &LimitScopeName{DisplayName: name}} }
	got := c.amounts([]LimitEntry{
		{Kind: kindSession, ResetsAt: now.Add(2 * time.Hour)},        // since 3h ago
		{Kind: kindWeeklyAll, ResetsAt: now.Add(6 * 24 * time.Hour)}, // since a day ago
		{Kind: kindWeeklyScoped, ResetsAt: now.Add(6 * 24 * time.Hour), Scope: model("Fable")},
		{Kind: kindWeeklyScoped, ResetsAt: now.Add(time.Hour), Scope: model("Opus 5.6")},
		{Kind: kindWeeklyScoped, ResetsAt: now.Add(time.Hour), Scope: &LimitScope{Surface: &LimitScopeName{DisplayName: "Cowork"}}},
		{Kind: "monthly", ResetsAt: now.Add(time.Hour)},
	})
	want := map[string]apiCost{
		kindSession:              {USD: 40, Partial: true},
		kindWeeklyAll:            {USD: 60, Partial: true},
		"weekly_scoped:Fable":    {USD: 40},
		"weekly_scoped:Opus 5.6": {USD: 40},
	}
	if len(got) != len(want) {
		t.Errorf("amounts = %+v, want %+v", got, want)
	}
	for key, cost := range want {
		if !near(got[key].USD, cost.USD) || got[key].Partial != cost.Partial {
			t.Errorf("%s = %+v, want %+v", key, got[key], cost)
		}
	}
	// No session open: nothing to price.
	if got := c.amounts([]LimitEntry{{Kind: kindSession}}); len(got) != 0 {
		t.Errorf("idle session: amounts = %+v, want none", got)
	}
}

// When a new 5-hour window opens, the status line says so minutes before the
// next poll. The amount on display is still the old window's, and beside "1%"
// it would be wildly wrong.
func TestCostGoesWithItsWindow(t *testing.T) {
	now := time.Now()
	limits := &UsageLimits{
		Limits:  []LimitEntry{{Kind: kindSession, Percent: 90, ResetsAt: now}, {Kind: kindWeeklyAll, Percent: 8, ResetsAt: now.Add(time.Hour)}},
		APICost: map[string]apiCost{kindSession: {USD: 41.2}, kindWeeklyAll: {USD: 300}},
	}
	rows := usageRows(mergeStatusLine(limits, &liveWindows{
		FiveHour: &UsageLimit{Utilization: 1, ResetsAt: now.Add(sessionWindow)},
		SevenDay: &UsageLimit{Utilization: 9, ResetsAt: now.Add(time.Hour + time.Second)},
	}))
	if rows[0].limit.Utilization != 1 || rows[0].note != "" {
		t.Errorf("new window: row = %+v, want 1%% and no amount", rows[0])
	}
	if rows[1].note == "" {
		t.Errorf("same window: row = %+v, want its amount kept", rows[1])
	}
	if len(limits.APICost) != 2 {
		t.Error("the polled amounts were changed; another goroutine may be reading them")
	}
}

// The amount belongs in the menu; the menu bar stays one short number. It
// also has to survive a status line update, which redraws from the last poll.
func TestCostIsOnTheRowNotInTheMenuBar(t *testing.T) {
	limits := &UsageLimits{
		Limits:  []LimitEntry{{Kind: kindWeeklyAll, Percent: 8}},
		APICost: map[string]apiCost{kindWeeklyAll: {USD: 41.2}},
	}
	row := usageRows(mergeStatusLine(limits, &liveWindows{SevenDay: &UsageLimit{Utilization: 9}}))[0]
	if got, want := formatRow(row, false), "≈$41.20 at API prices"; !strings.Contains(got, want) {
		t.Errorf("row = %q, want it to say %q", got, want)
	}
	if got := menuBarTitle(row, true); strings.Contains(got, "$") {
		t.Errorf("menu bar = %q, want no amount", got)
	}
	for cost, want := range map[apiCost]string{
		{USD: 0}:                   "≈$0.00 at API prices",
		{USD: 1234.5}:              "≈$1234 at API prices",
		{USD: 41.2, Partial: true}: "≈$41.20+ at API prices",
	} {
		if got := costNote(cost); got != want {
			t.Errorf("costNote(%+v) = %q, want %q", cost, got, want)
		}
	}
}
