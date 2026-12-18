package auth

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
)

func TestFullTableIsRecordedOncePerInterval(t *testing.T) {
	var events, logs bytes.Buffer
	e := setupCfg(t, Config{MaxFailures: 1, MaxLimitIPs: 1,
		Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	e.m.audit = audit.New(&events)
	// Each client uses its own name, so no user backoff interferes.
	attempt := func(remote string) (int, string, string) {
		e.remote = remote
		host, _, _ := strings.Cut(remote, ":")
		w := e.do("POST", "/login", `{"username":"u`+host+`","password":"x"}`, nil, nil)
		return w.Code, w.Header().Get("Retry-After"), w.Body.String()
	}
	attempt("10.0.0.1:1") // fills the only IP slot with an active lock

	code, retry, body := attempt("10.0.0.2:1")
	if code != 429 || retry != "30" || !strings.Contains(body, "rate_limited") {
		t.Fatalf("full table = %d, Retry-After %q, %s; want the generic 429", code, retry, body)
	}
	for range 20 {
		attempt("10.0.0.3:1")
	}
	if n := strings.Count(events.String(), "limit_table_full"); n != 1 {
		t.Fatalf("limit_table_full records = %d, want 1: %s", n, events.String())
	}
	if strings.Contains(events.String(), `"detail":"rate limit"`) {
		t.Errorf("rejections of a full table also recorded as rate limit: %s", events.String())
	}
	if !strings.Contains(logs.String(), "level=ERROR") || !strings.Contains(logs.String(), "ALARM") {
		t.Errorf("server log lacks the alarm: %s", logs.String())
	}

	// The ordinary lock keeps its own reason and is recorded every time.
	events.Reset()
	attempt("10.0.0.1:1")
	attempt("10.0.0.1:1")
	if n := strings.Count(events.String(), `"detail":"rate limit"`); n != 2 {
		t.Errorf("rate limit records = %d, want 2: %s", n, events.String())
	}

	events.Reset()
	e.now = e.now.Add(time.Minute)
	attempt("10.0.0.2:1")
	if !strings.Contains(events.String(), "limit_table_full suppressed=20") {
		t.Errorf("next record = %s, want limit_table_full suppressed=20", events.String())
	}
}

func TestFullTableSummaryPerScope(t *testing.T) {
	var events bytes.Buffer
	e := setupCfg(t, Config{})
	e.m.audit = audit.New(&events)
	report := func(scope string) {
		if n, ok := e.m.limit.reportFull(scope, e.now); ok {
			e.m.recordTableFull(nil, scope, "", n)
		}
	}
	report("login")
	report("login")
	report("login")
	report("setup") // its own throttle, not swallowed by login
	if n := strings.Count(events.String(), "limit_table_full"); n != 2 || !strings.Contains(events.String(), "setup_blocked") {
		t.Fatalf("records = %d, want one per scope: %s", n, events.String())
	}

	events.Reset()
	e.m.prune() // interval not over yet
	if events.Len() != 0 {
		t.Fatalf("early summary: %s", events.String())
	}
	e.now = e.now.Add(time.Minute)
	e.m.prune()
	e.m.prune() // reported once only
	got := events.String()
	if strings.Count(got, "limit_table_full") != 1 || !strings.Contains(got, `"audit":"login_blocked"`) ||
		!strings.Contains(got, "limit_table_full suppressed=2") {
		t.Errorf("summary = %s, want one login_blocked with suppressed=2", got)
	}
}
