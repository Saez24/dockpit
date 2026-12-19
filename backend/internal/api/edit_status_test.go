package api

import (
	"testing"
	"time"
)

// TestEditJobPollingExpires covers CU-11 in dockpitd: polling an edit or
// create job never extends the elevation; after 15 minutes the route answers
// 403 elevation_required without asking the helper.
func TestEditJobPollingExpires(t *testing.T) {
	const path = "/api/docker/edit-jobs/" + testJob
	const helper = "GET /v1/docker/edit-jobs/" + testJob
	e := newStackEnv(t)
	e.fake.set(helper, stackJSON(200, map[string]any{"jobId": testJob}))
	for i := 1; i <= 16*60; i++ {
		e.clock.add(time.Second)
		before := e.fake.callCount()
		w := e.do("GET", path, "", nil, e.s)
		if expired := time.Duration(i)*time.Second >= 15*time.Minute; !expired {
			if w.Code != 200 {
				t.Fatalf("after %ds: %d %s", i, w.Code, w.Body)
			}
		} else if w.Code != 403 || errCode(t, w) != "elevation_required" || e.fake.callCount() != before {
			t.Fatalf("after %ds: %d %s, helper calls %d", i, w.Code, w.Body, e.fake.callCount()-before)
		}
	}
	// Helper-side expiry (the helper answers in plain text): the local grant
	// is dropped, the next poll never reaches the helper.
	s := e.loginAs(t, "alex")
	e.fake.set(helper, stackRaw(403, "text/plain; charset=utf-8", "elevation required\n"))
	if w := e.do("GET", path, "", nil, s); w.Code != 403 || errCode(t, w) != "elevation_required" {
		t.Fatalf("helper expiry = %d %s", w.Code, w.Body)
	}
	before := e.fake.callCount()
	if w := e.do("GET", path, "", nil, s); w.Code != 403 || e.fake.callCount() != before {
		t.Errorf("poll after helper expiry = %d, helper calls %d", w.Code, e.fake.callCount()-before)
	}
}
