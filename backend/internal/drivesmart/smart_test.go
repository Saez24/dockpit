package drivesmart

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestParseReading(t *testing.T) {
	reading, ok := parseReading([]byte(`{"smart_status":{"passed":false},"temperature":{"current":43},"serial_number":"redacted"}`))
	if !ok || reading.Passed == nil || *reading.Passed || reading.TemperatureC == nil || *reading.TemperatureC != 43 {
		t.Fatalf("parseReading = %+v, %v", reading, ok)
	}
	if _, ok := parseReading([]byte(`{"temperature":{"current":200}}`)); ok {
		t.Error("accepted out-of-range temperature")
	}
	if _, ok := parseReading([]byte(`{"smartctl":{"exit_status":2}}`)); ok {
		t.Error("accepted unavailable reading")
	}
}

func TestCappedOutput(t *testing.T) {
	var out cappedOutput
	if _, err := io.Copy(&out, io.LimitReader(strings.NewReader(strings.Repeat("a", 129<<10)), 129<<10)); err == nil {
		t.Fatal("accepted output exceeding the cap")
	}
	if out.buffer.Len() > 128<<10 {
		t.Fatal("retained bytes exceeding the cap")
	}
}

func TestCanceledScanStillRateLimited(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	reader := New(func(context.Context) []string { return nil })
	old := map[string]Reading{"disk": {}}
	reader.saved = old
	if reading := reader.Read(ctx); len(reading) != 1 {
		t.Fatalf("canceled scan did not retain cached data: %+v", reading)
	}
	reader.mu.Lock()
	defer reader.mu.Unlock()
	if !time.Now().Before(reader.until) {
		t.Fatal("canceled scan did not set refresh interval")
	}
}
