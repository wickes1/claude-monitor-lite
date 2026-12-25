package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// classifyUpdate encodes what the menu bar may show after a failed fetch. The
// key case: with cached data, a transient failure that persists (an expired
// token over a weekend, an outage) must eventually show "Error" — otherwise the
// menu bar presents frozen numbers as current. Only a 429 keeps stale data
// indefinitely, because its backoff recovers on its own.
func TestClassifyUpdate(t *testing.T) {
	authErr := fmt.Errorf("%w: detail", ErrAuthFailed)
	transientErr := fmt.Errorf("%w: detail", ErrTransient)
	rateLimitErr := &RateLimitError{}
	unknownErr := errors.New("something unexpected")
	past := maxTransientErrors + 1

	cases := []struct {
		name      string
		err       error
		count     int
		haveCache bool
		want      updateAction
	}{
		{"auth failure shows login immediately", authErr, 1, true, actionShowAuth},
		{"auth failure outranks transient count", authErr, 99, true, actionShowAuth},
		{"first transient keeps stale data", transientErr, 1, true, actionKeepStale},
		{"transient at tolerance boundary keeps stale", transientErr, maxTransientErrors, true, actionKeepStale},
		{"persistent transient shows error despite cache", transientErr, past, true, actionShowError},
		{"persistent 429 with cache keeps stale", rateLimitErr, 99, true, actionKeepStale},
		{"persistent 429 on cold start shows error", rateLimitErr, past, false, actionShowError},
		{"unknown error shows error immediately", unknownErr, 1, true, actionShowError},
	}

	for _, tc := range cases {
		if got := classifyUpdate(tc.err, tc.count, tc.haveCache); got != tc.want {
			t.Errorf("%s: classifyUpdate(%v, %d, %v) = %v, want %v",
				tc.name, tc.err, tc.count, tc.haveCache, got, tc.want)
		}
	}
}

// A rate-limited account is polled less often, and never sooner than the
// server's Retry-After, jitter included.
func TestNextPollDelay(t *testing.T) {
	for _, tc := range []struct {
		name              string
		rateLimitFailures int
		retryAfter, want  time.Duration
	}{
		{"not rate limited", 0, 0, refreshInterval},
		{"first 429 stays at base", 1, 0, refreshInterval},
		{"second 429 backs off", 2, 0, maxBackoffInterval},
		{"longer Retry-After wins", 1, 600 * time.Second, 600 * time.Second},
		{"shorter Retry-After is ignored", 2, time.Second, maxBackoffInterval},
	} {
		got := nextPollDelay(tc.rateLimitFailures, tc.retryAfter)
		if got != tc.want {
			t.Errorf("%s: nextPollDelay = %v, want %v", tc.name, got, tc.want)
		}
		for range 200 {
			if j := withJitter(got); j < got || j > got+got/10 {
				t.Fatalf("%s: withJitter(%v) = %v, want up to 10%% more", tc.name, got, j)
			}
		}
	}
}

// A reset is shown to the nearest ten minutes, and rounding up over midnight
// must take the date with it: shown under the old date, a reset minutes away
// would read as almost a day overdue.
func TestFormatResetTime(t *testing.T) {
	at := func(day, hour, minute, second int) time.Time {
		return time.Date(2026, 12, day, hour, minute, second, 0, time.Local)
	}
	for _, tc := range []struct {
		reset time.Time
		want  string
	}{
		{at(24, 22, 49, 59), "2026-12-24 22:50"},
		{at(24, 22, 4, 0), "2026-12-24 22:00"},
		{at(24, 23, 57, 0), "2026-12-25 00:00"},
		{at(31, 23, 59, 59), "2027-01-01 00:00"},
	} {
		if got := formatResetTime(tc.reset); got != tc.want {
			t.Errorf("formatResetTime(%v) = %q, want %q", tc.reset, got, tc.want)
		}
	}
}

func TestIsOurProcess(t *testing.T) {
	// The running test binary is "claude-monitor-lite.test" — our process.
	if !isOurProcess(os.Getpid()) {
		t.Error("isOurProcess(self) = false, want true")
	}
	if isOurProcess(-1) {
		t.Error("isOurProcess(-1) = true, want false")
	}
	if isOurProcess(0) {
		t.Error("isOurProcess(0) = true, want false")
	}
	// A live process of another program: the PID file's number, reused.
	if isOurProcess(1) {
		t.Error("isOurProcess(launchd) = true, want false")
	}
}

func TestCreatePIDFileExclusive(t *testing.T) {
	old := pidFile
	pidFile = filepath.Join(t.TempDir(), "test.pid")
	defer func() { pidFile = old }()

	if err := createPIDFile(); err != nil {
		t.Fatalf("first createPIDFile failed: %v", err)
	}
	if err := createPIDFile(); err == nil {
		t.Error("second createPIDFile succeeded, want it to refuse an existing file")
	}
	if pid, ok := readValidPID(); !ok || pid != os.Getpid() {
		t.Errorf("readValidPID = %d, %v, want this process", pid, ok)
	}
	if left, _ := os.ReadDir(filepath.Dir(pidFile)); len(left) != 1 {
		t.Errorf("%d files left, want the PID file alone", len(left))
	}
}
