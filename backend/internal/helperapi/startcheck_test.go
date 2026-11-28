package helperapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/docker"
	"github.com/Saez24/dockpit/internal/dockeredit"
)

// probeFunc adapts a function to LabelProbe.
type probeFunc func(ctx context.Context, id string) (map[string]string, error)

func (f probeFunc) ContainerLabels(ctx context.Context, id string) (map[string]string, error) {
	return f(ctx, id)
}

// TestStartGateWithoutEdit covers IP-6 and E-6 with the edit module off:
// a labelled container is never started and never reaches the proxy, also
// when the label inspect fails or times out.
func TestStartGateWithoutEdit(t *testing.T) {
	labelled := map[string]string{dockeredit.JobLabel: "AAAAAAAAAAAAAAAAAAAAAA"}
	tests := []struct {
		name    string
		probe   LabelProbe
		action  string
		status  int
		code    string
		proxied int
		audit   string
	}{
		{"labelled, edit off", probeFunc(func(context.Context, string) (map[string]string, error) { return labelled, nil }),
			"start", 503, dockeredit.ErrCodeStartUnavailable, 0, "start unavailable"},
		{"labelled restart, edit off", probeFunc(func(context.Context, string) (map[string]string, error) { return labelled, nil }),
			"restart", 503, dockeredit.ErrCodeStartUnavailable, 0, "restart unavailable"},
		{"inspect timeout", probeFunc(func(ctx context.Context, _ string) (map[string]string, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}), "start", 409, "", 0, "start locked"},
		{"docker unreachable", probeFunc(func(context.Context, string) (map[string]string, error) {
			return nil, errors.New("dial unix: connection refused")
		}), "start", 503, dockeredit.ErrCodeStartUnavailable, 0, "start unavailable"},
		{"no probe", nil, "start", 503, dockeredit.ErrCodeStartUnavailable, 0, "start unavailable"},
		{"not found", probeFunc(func(context.Context, string) (map[string]string, error) { return nil, ErrContainerNotFound }),
			"start", 404, "", 0, "start failed"},
		{"unlabelled uses the proxy", probeFunc(func(context.Context, string) (map[string]string, error) {
			return map[string]string{"app": "x"}, nil
		}), "start", 204, "", 1, "start success"},
		{"stop stays unchecked", probeFunc(func(context.Context, string) (map[string]string, error) {
			t.Error("stop must not inspect labels")
			return labelled, nil
		}), "stop", 204, "", 1, "stop success"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			proxied := 0
			var audits []string
			var events []dockeredit.AuditEvent
			s := &Server{
				ClientUID:        uint32(os.Getuid()),
				Auth:             func(string, string) error { return nil },
				Authorize:        func(string) ([]string, bool) { return nil, true },
				ElevateAuthorize: func(string) bool { return true },
				StartProbe:       tc.probe,
				DockerProxy: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					proxied++
					w.WriteHeader(http.StatusNoContent)
				}),
				DockerAudit: func(action, outcome, _, _ string) { audits = append(audits, action+" "+outcome) },
				EditAudit:   func(ev dockeredit.AuditEvent) { events = append(events, ev) },
			}
			c := NewClient(startServer(t, s))
			token, err := c.Elevate(t.Context(), "admin", "pw")
			if err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("a", 64)
			req, _ := http.NewRequestWithContext(t.Context(), "POST", "http://helper/containers/"+id+"/"+tc.action, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			start := time.Now()
			resp, err := c.http.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tc.status || proxied != tc.proxied {
				t.Fatalf("status %d (proxied %d), want %d (%d): %s", resp.StatusCode, proxied, tc.status, tc.proxied, body)
			}
			if tc.code != "" {
				var b checkedStartBody
				if json.Unmarshal(body, &b) != nil || b.Error != tc.code || resp.Header.Get("Content-Type") != "application/json" {
					t.Errorf("body = %s", body)
				}
			}
			if tc.status == 409 && (strings.TrimSpace(string(body)) != "edit in progress" || time.Since(start) > 2*labelInspectTimeout) {
				t.Errorf("timeout answer %q after %v", body, time.Since(start))
			}
			if strings.Join(audits, ",") != tc.audit {
				t.Errorf("docker audit = %v, want %s", audits, tc.audit)
			}
			if tc.audit == "start unavailable" && (len(events) != 1 || events[0].Operation != "checked_start" || events[0].Outcome != "unavailable") {
				t.Errorf("checked_start audit = %+v", events)
			}
		})
	}
}

// TestHTTPLabelProbe reads only Config.Labels by full ID.
func TestHTTPLabelProbe(t *testing.T) {
	id := strings.Repeat("b", 64)
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	hs := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.RequestURI)
		if strings.Contains(r.URL.Path, strings.Repeat("c", 64)) {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"Id":"`+id+`","Config":{"Labels":{"`+dockeredit.JobLabel+`":"X"}},"State":{"Status":"exited"}}`)
	})}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	p := NewLabelProbe(sock)
	labels, err := p.ContainerLabels(t.Context(), id)
	if err != nil || labels[dockeredit.JobLabel] != "X" {
		t.Fatalf("labels = %v, %v", labels, err)
	}
	if _, err := p.ContainerLabels(t.Context(), strings.Repeat("c", 64)); !errors.Is(err, ErrContainerNotFound) {
		t.Errorf("missing container: %v", err)
	}
	if _, err := p.ContainerLabels(t.Context(), "name"); !errors.Is(err, ErrContainerNotFound) {
		t.Errorf("name instead of id: %v", err)
	}
	if strings.Join(paths, ",") != "GET /v1.44/containers/"+id+"/json,GET /v1.44/containers/"+strings.Repeat("c", 64)+"/json" {
		t.Errorf("docker requests = %v", paths)
	}
}

// TestCheckedStartBudgetFits is E-1: the checked start always ends before
// dockpitd gives up (docker.ActionTimeout) and before the helper's
// WriteTimeout cuts the answer.
func TestCheckedStartBudgetFits(t *testing.T) {
	const margin = 2 * time.Second
	if dockeredit.CheckedStartBudget+margin > docker.ActionTimeout || docker.ActionTimeout >= ServerWriteTimeout {
		t.Errorf("budget %v + %v, dockpitd %v, helper WriteTimeout %v", dockeredit.CheckedStartBudget, margin, docker.ActionTimeout, ServerWriteTimeout)
	}
	if labelInspectTimeout != dockeredit.LabelInspectTimeout {
		t.Error("label inspect outside the budget")
	}
}
