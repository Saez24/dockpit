package audit

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/imagepull"
)

func TestPullEvents(t *testing.T) {
	var buf bytes.Buffer
	a := New(&buf)
	raw := "Foo/x:1\n{\"inject\":true} " + strings.Repeat("A", 400)
	a.HelperPull(imagepull.AuditEvent{Operation: imagepull.OpStart, Outcome: "registry_not_allowed", User: "admin", Ref: raw, JobID: "not-a-job"})
	a.Pull(httptest.NewRequest("POST", "/api/docker/images/pull", nil), imagepull.AuditEvent{
		Operation: imagepull.OpEnd, Outcome: imagepull.OutcomePulled, Code: imagepull.CodePulled, User: "admin",
		JobID: "AAAAAAAAAAAAAAAAAAAAAA", Ref: "docker.io/library/nginx:1", BytesTotal: 42, Layers: 3,
	})
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %d: %s", len(lines), buf.String())
	}
	var first, second map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if first["audit"] != "helper_docker_image_pull_start" || len(first["ref"].(string)) != 255 ||
		strings.ContainsAny(first["ref"].(string), "F\n{\" ") || first["job"] != "" {
		t.Errorf("helper line = %v", first)
	}
	if second["audit"] != "docker_image_pull_end" || second["ref"] != "docker.io/library/nginx:1" ||
		second["bytes_total"] != float64(42) || second["job"] != "AAAAAAAAAAAAAAAAAAAAAA" {
		t.Errorf("web line = %v", second)
	}
}

// TestEditWarnLevel is E-3: a warn event carries level WARN, ordinary
// lines keep no level.
func TestEditWarnLevel(t *testing.T) {
	var buf bytes.Buffer
	a := New(&buf)
	a.HelperEdit(dockeredit.AuditEvent{Operation: "checked_start", Outcome: "unverified", Severity: "warn", Note: "exited_before_check"})
	a.HelperEdit(dockeredit.AuditEvent{Operation: "checked_start", Outcome: "success"})
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"level":"WARN"`) || !strings.Contains(lines[0], `"severity":"warn"`) ||
		strings.Contains(lines[1], `"level"`) || !strings.Contains(lines[1], `"audit":"helper_docker_checked_start"`) {
		t.Errorf("lines = %s", buf.String())
	}
}
