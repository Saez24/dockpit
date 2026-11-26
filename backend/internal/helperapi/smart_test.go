package helperapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/drivesmart"
)

// startSMART serves a helper with only a fake SMART source and returns an
// HTTP client dialing its Unix socket, so SO_PEERCRED is exercised for real.
func startSMART(t *testing.T, uid uint32, calls *atomic.Int32) *http.Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	passed, temp := true, 37.0
	s := &Server{
		ClientUID: uid,
		SMART: func(context.Context) map[string]drivesmart.Reading {
			calls.Add(1)
			return map[string]drivesmart.Reading{
				"/dev/sda":     {Passed: &passed, TemperatureC: &temp},
				"/dev/nvme0n1": {Passed: &passed},
			}
		},
	}
	hs := &http.Server{Handler: s.Handler(), ConnContext: ConnContext, ReadHeaderTimeout: time.Second}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	return NewClient(sock).http
}

func getSMART(t *testing.T, c *http.Client, method string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://helper/v1/drives/smart", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestDriveSMARTAllowedPeer(t *testing.T) {
	var calls atomic.Int32
	c := startSMART(t, uint32(os.Getuid()), &calls)
	resp := getSMART(t, c, http.MethodGet)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/drives/smart status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var got map[string]drivesmart.Reading
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	sda, ok := got["/dev/sda"]
	if len(got) != 2 || !ok || sda.Passed == nil || !*sda.Passed || sda.TemperatureC == nil || *sda.TemperatureC != 37 {
		t.Errorf("readings = %+v, want sda passed at 37 °C plus nvme0n1", got)
	}
	if nvme := got["/dev/nvme0n1"]; nvme.TemperatureC != nil {
		t.Errorf("nvme0n1 temperature = %v, want omitted", *nvme.TemperatureC)
	}
}

func TestDriveSMARTClient(t *testing.T) {
	var calls atomic.Int32
	sock := filepath.Join(t.TempDir(), "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	passed := false
	s := &Server{ClientUID: uint32(os.Getuid()), SMART: func(context.Context) map[string]drivesmart.Reading {
		calls.Add(1)
		return map[string]drivesmart.Reading{"/dev/sdb": {Passed: &passed}}
	}}
	hs := &http.Server{Handler: s.Handler(), ConnContext: ConnContext, ReadHeaderTimeout: time.Second}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })

	got, err := NewClient(sock).DriveSMART(t.Context())
	if err != nil {
		t.Fatalf("DriveSMART() error = %v", err)
	}
	if r, ok := got["/dev/sdb"]; !ok || r.Passed == nil || *r.Passed {
		t.Errorf("DriveSMART() = %+v, want /dev/sdb failed", got)
	}
}

func TestDriveSMARTForeignPeerRejected(t *testing.T) {
	var calls atomic.Int32
	c := startSMART(t, uint32(os.Getuid())+12345, &calls)
	resp := getSMART(t, c, http.MethodGet)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign peer status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("SMART called %d times for foreign peer, want 0", n)
	}
}

func TestDriveSMARTMethodNotAllowed(t *testing.T) {
	var calls atomic.Int32
	c := startSMART(t, uint32(os.Getuid()), &calls)
	resp := getSMART(t, c, http.MethodPost)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want %d", resp.StatusCode, http.StatusMethodNotAllowed)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("SMART called %d times for POST, want 0", n)
	}
}

func TestDriveSMARTNotRegisteredWithoutSource(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ClientUID: uint32(os.Getuid())}
	hs := &http.Server{Handler: s.Handler(), ConnContext: ConnContext, ReadHeaderTimeout: time.Second}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	resp := getSMART(t, NewClient(sock).http, http.MethodGet)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status without SMART source = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
}
