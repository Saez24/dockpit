package helperapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestElevationGrantDeadlines(t *testing.T) {
	now := time.Unix(1000, 0)
	var grants elevationGrants
	idle, ok := grants.issue("admin", now)
	if !ok || grants.use(idle, now.Add(elevationIdle)) != "" {
		t.Fatal("unused grant must expire at its idle deadline")
	}

	active, ok := grants.issue("admin", now)
	if !ok {
		t.Fatal("grant was not issued")
	}
	for elapsed := 10 * time.Minute; elapsed < elevationMax; elapsed += 10 * time.Minute {
		if got := grants.use(active, now.Add(elapsed)); got != "admin" {
			t.Fatalf("active grant at %v: user = %q", elapsed, got)
		}
	}
	if grants.use(active, now.Add(elevationMax)) != "" {
		t.Fatal("activity must not extend the absolute deadline")
	}
}

func TestBearerRequiresUnambiguousScheme(t *testing.T) {
	var grants elevationGrants
	token, ok := grants.issue("admin", time.Now())
	if !ok {
		t.Fatal("grant was not issued")
	}
	req := httptest.NewRequest(http.MethodPost, "/containers/example/start", nil)
	req.Header.Set("Authorization", token)
	if bearer(req) != "" {
		t.Fatal("accepted a token without the Bearer scheme")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if bearer(req) != token {
		t.Fatal("rejected the Bearer token")
	}
	req.Header.Add("Authorization", "Bearer "+token)
	if bearer(req) != "" {
		t.Fatal("accepted multiple authorization headers")
	}
}
