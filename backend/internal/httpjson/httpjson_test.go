package httpjson

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDecode(t *testing.T) {
	type req struct {
		A string `json:"a"`
	}
	tests := []struct {
		name, ct, body string
		wantErr        error
	}{
		{"ok", "application/json", `{"a":"x"}`, nil},
		{"ok with charset", "application/json; charset=utf-8", `{"a":"x"}`, nil},
		{"missing content type", "", `{"a":"x"}`, ErrMediaType},
		{"wrong content type", "text/plain", `{"a":"x"}`, ErrMediaType},
		{"unknown field", "application/json", `{"a":"x","b":1}`, ErrBody},
		{"trailing value", "application/json", `{"a":"x"}{"a":"y"}`, ErrBody},
		{"trailing garbage", "application/json", `{"a":"x"} x`, ErrBody},
		{"too large", "application/json", `{"a":"` + strings.Repeat("x", 100) + `"}`, ErrBody},
		{"empty", "application/json", ``, ErrBody},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
			if tc.ct != "" {
				r.Header.Set("Content-Type", tc.ct)
			}
			var v req
			err := Decode(httptest.NewRecorder(), r, &v, 64)
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("Decode(%q) = %v, want %v", tc.body, err, tc.wantErr)
			}
		})
	}
}

func TestErrorFormat(t *testing.T) {
	w := httptest.NewRecorder()
	Error(w, 404, CodeNotFound)
	if got := strings.TrimSpace(w.Body.String()); got != `{"error":"not_found"}` {
		t.Errorf("body = %s", got)
	}
	if w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("headers = %v", w.Header())
	}
}

func TestRateLimitedRoundsUp(t *testing.T) {
	for wait, want := range map[time.Duration]string{0: "1", 1500 * time.Millisecond: "2", time.Minute: "60"} {
		w := httptest.NewRecorder()
		RateLimited(w, wait)
		if w.Code != 429 || w.Header().Get("Retry-After") != want {
			t.Errorf("RateLimited(%v): %d Retry-After=%q, want 429 %q", wait, w.Code, w.Header().Get("Retry-After"), want)
		}
	}
}
