package imagepull

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const alpine = "docker.io/library/alpine:3.20"

func pullErrOf(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("error %v is not *Error", err)
	}
	return e
}

// waitDone waits for the job to end and returns its status.
func waitDone(t *testing.T, s *Service, id string) *Status {
	t.Helper()
	s.Wait()
	st, err := s.Status(testUser, id)
	if err != nil {
		t.Fatalf("Status(%s): %v", id, err)
	}
	return st
}

func TestPullSuccessFixture(t *testing.T) {
	e := newFakeEngine()
	e.fixedStream(alpine, fixture(t, "pull_overlay2.jsonl"))
	s, al, _ := newTestService(t, e, newFakeSpace())
	res, created, err := s.Pull(t.Context(), testUser, "alpine:3.20")
	if err != nil || !created || res.Ref != alpine || !ReJobID.MatchString(res.JobID) || res.PinnedByDigest {
		t.Fatalf("Pull = %+v, %v, %v", res, created, err)
	}
	st := waitDone(t, s, res.JobID)
	if st.Outcome == nil || *st.Outcome != OutcomePulled || st.Code != "" || st.Phase != PhaseDone || st.Message != Messages[CodePulled] {
		t.Fatalf("status = %+v", st)
	}
	if st.Bytes != (Bytes{Current: 3001000, Total: 3001000}) || st.Layers != (Layers{Total: 3, Done: 3, Cached: 1}) {
		t.Errorf("progress = %+v %+v", st.Bytes, st.Layers)
	}
	if st.ImageID == nil || *st.ImageID != testImgID || !st.Valid(res.JobID) {
		t.Errorf("imageId = %v, valid %v", st.ImageID, st.Valid(res.JobID))
	}
	if got := strings.Join(e.creates, ","); got != "docker.io/library/alpine|3.20" {
		t.Errorf("creates = %q", got)
	}
	start, _ := al.last(OpStart)
	end, _ := al.last(OpEnd)
	if start.Outcome != "started" || start.Ref != alpine || start.Registry != "docker.io" || start.JobID != res.JobID {
		t.Errorf("start audit = %+v", start)
	}
	if end.Outcome != OutcomePulled || end.Code != CodePulled || end.ImageID != testImgID || end.BytesTotal != 3001000 || end.Layers != 3 {
		t.Errorf("end audit = %+v", end)
	}
}

func TestPullDigestVerification(t *testing.T) {
	ref := "nginx:1.27@" + testDigest
	canonical := "docker.io/library/nginx:1.27@" + testDigest
	tests := []struct {
		name        string
		repoDigests []string
		code        string
	}{
		{"short hub form", []string{"nginx@" + testDigest}, CodePulled},
		{"other digest", []string{"nginx@sha256:" + strings.Repeat("0", 64)}, CodeVerifyFailed},
		{"none", nil, CodeVerifyFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newFakeEngine()
			e.pulled.RepoDigests = tc.repoDigests
			e.fixedStream(canonical, fixture(t, "pull_overlay2.jsonl"))
			s, al, _ := newTestService(t, e, newFakeSpace())
			res, _, err := s.Pull(t.Context(), testUser, ref)
			if err != nil || !res.PinnedByDigest {
				t.Fatalf("Pull = %+v, %v", res, err)
			}
			st := waitDone(t, s, res.JobID)
			end, _ := al.last(OpEnd)
			if end.Code != tc.code {
				t.Errorf("code = %q, want %q (status %+v)", end.Code, tc.code, st)
			}
			if tc.code == CodePulled && (st.RepoDigest == nil || *st.RepoDigest != "docker.io/library/nginx@"+testDigest) {
				t.Errorf("repoDigest = %v", st.RepoDigest)
			}
			// P-N6: only the digest is pulled.
			if got := e.creates[0]; got != "docker.io/library/nginx|"+testDigest {
				t.Errorf("create = %q", got)
			}
			start, _ := al.last(OpStart)
			if start.Tag != "1.27" || start.Digest != testDigest || !start.PinnedByDigest {
				t.Errorf("start audit = %+v (F-3: tag and digest)", start)
			}
		})
	}
}

func TestPullVerifyFailures(t *testing.T) {
	tests := []struct {
		name   string
		pulled Image
		code   string
		msg    string
	}{
		{"image missing afterwards", Image{}, CodeVerifyFailed, Messages[CodeVerifyFailed]},
		{"wrong architecture", Image{ID: testImgID, Os: "linux", Architecture: "arm64"}, CodePlatformUnavailable, Messages[CodePlatformUnavailable] + msgPlatformKept},
		{"bad image id", Image{ID: "sha256:xyz", Os: "linux", Architecture: "amd64"}, CodeVerifyFailed, Messages[CodeVerifyFailed]},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newFakeEngine()
			e.pulled = tc.pulled
			e.fixedStream(alpine, fixture(t, "pull_overlay2.jsonl"))
			s, _, _ := newTestService(t, e, newFakeSpace())
			res, _, err := s.Pull(t.Context(), testUser, "alpine:3.20")
			if err != nil {
				t.Fatal(err)
			}
			st := waitDone(t, s, res.JobID)
			if st.Code != tc.code || *st.Outcome != OutcomeFailed || st.Message != tc.msg {
				t.Errorf("status = %+v, want %s", st, tc.code)
			}
		})
	}
}

// TestPullRefusals covers the synchronous checks of spec §5.1: no Docker
// pull is started in any case.
func TestPullRefusals(t *testing.T) {
	tests := []struct {
		name      string
		ref       string
		setup     func(*Service, *fakeEngine, *fakeSpace)
		status    int
		code      string
		violation string
		auditRef  string
		outcome   string
	}{
		{"P-N1 no tag", "nginx", nil, 422, CodeInvalidInput, dockeredit.CodeRefTagRequired, "nginx", dockeredit.CodeRefTagRequired},
		{"P-N2 foreign registry", "registry.example.com/a:1", nil, 422, CodeInvalidInput, dockeredit.CodeRegistryNotAllowed, "registry.example.com/a:1", dockeredit.CodeRegistryNotAllowed},
		{"P-N2 sanitized", "Registry.Example.com/a:1", nil, 422, CodeInvalidInput, dockeredit.CodeRegistryNotAllowed, "?egistry.?xample.com/a:1", dockeredit.CodeRegistryNotAllowed},
		{"P-N4 invalid raw not audited", "NGINX:1", nil, 422, CodeInvalidInput, dockeredit.CodeRefInvalid, "", "invalid"},
		{"P-N4 image id", "sha256:" + strings.Repeat("a", 64), nil, 422, CodeInvalidInput, dockeredit.CodeRefInvalid, "", "invalid"},
		{"P-N7 key missing", "nginx:1", func(s *Service, _ *fakeEngine, _ *fakeSpace) { s.Registries = nil }, 422, CodePullUnsupported, "", "", CodePullUnsupported},
		{"P-N7 empty", "nginx:1", func(s *Service, _ *fakeEngine, _ *fakeSpace) { s.Registries = &[]string{} }, 422, CodePullUnsupported, "", "", CodePullUnsupported},
		{"old api", "nginx:1", func(_ *Service, e *fakeEngine, _ *fakeSpace) { e.version.APIVersion = "1.41" }, 422, CodePullUnsupported, "", "", CodePullUnsupported},
		{"P-N4a insecure", "ghcr.io/a/b:1", func(_ *Service, e *fakeEngine, _ *fakeSpace) {
			e.info.RegistryConfig.IndexConfigs = map[string]IndexConfig{"ghcr.io": {Name: "ghcr.io", Secure: false}, "docker.io": {Name: "docker.io", Secure: true}}
		}, 422, CodeRegistryInsecure, "", "ghcr.io/a/b:1", CodeRegistryInsecure},
		{"P-N8 present", "nginx:1", func(_ *Service, e *fakeEngine, _ *fakeSpace) {
			e.images["docker.io/library/nginx:1"] = Image{ID: testImgID}
		}, 409, CodeImagePresent, "", "docker.io/library/nginx:1", CodeImagePresent},
		{"start reserve", "nginx:1", func(_ *Service, _ *fakeEngine, sp *fakeSpace) {
			sp.set("/var/lib/docker", FSStat{Avail: 10*gib + gib/2, Size: 200 * gib}) // R = 10 GiB, needs 11
		}, 422, CodeInsufficientSpace, "", "docker.io/library/nginx:1", CodeInsufficientSpace},
		{"IP-14 relative root", "nginx:1", func(_ *Service, e *fakeEngine, _ *fakeSpace) { e.info.DockerRootDir = "var/lib/docker" }, 422, CodePullUnsupported, "", "docker.io/library/nginx:1", CodePullUnsupported},
		{"IP-14 dotdot root", "nginx:1", func(_ *Service, e *fakeEngine, _ *fakeSpace) { e.info.DockerRootDir = "/var/lib/../lib/docker" }, 422, CodePullUnsupported, "", "docker.io/library/nginx:1", CodePullUnsupported},
		{"containerd root missing", "nginx:1", func(_ *Service, e *fakeEngine, _ *fakeSpace) {
			e.info.DriverStatus = [][]string{{"driver-type", "io.containerd.snapshotter.v1"}}
		}, 422, CodePullUnsupported, "", "docker.io/library/nginx:1", CodePullUnsupported},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, sp := newFakeEngine(), newFakeSpace()
			s, al, _ := newTestService(t, e, sp)
			if tc.setup != nil {
				tc.setup(s, e, sp)
			}
			_, _, err := s.Pull(t.Context(), testUser, tc.ref)
			pe := pullErrOf(t, err)
			if pe.Status != tc.status || pe.Code != tc.code {
				t.Fatalf("Pull(%q) = %d %s, want %d %s", tc.ref, pe.Status, pe.Code, tc.status, tc.code)
			}
			if tc.violation != "" && (len(pe.Violations) != 1 || pe.Violations[0].Code != tc.violation) {
				t.Errorf("violations = %v, want %s", pe.Violations, tc.violation)
			}
			if tc.code == CodeImagePresent && pe.ImageID != testImgID {
				t.Errorf("imageId = %q", pe.ImageID)
			}
			if n := e.createCount(); n != 0 {
				t.Errorf("POST /images/create called %d times", n)
			}
			ev, ok := al.last(OpStart)
			if !ok || ev.Outcome != tc.outcome || ev.Ref != tc.auditRef {
				t.Errorf("audit = %+v, want outcome %q ref %q", ev, tc.outcome, tc.auditRef)
			}
			for _, ev := range al.all() {
				if strings.Contains(fmt.Sprintf("%+v", ev), "NGINX") {
					t.Errorf("raw input in audit: %+v (IP-11)", ev)
				}
			}
			// The lock is free again.
			if !s.run.TryLock() {
				t.Fatal("pull lock still held after a refusal")
			}
			s.run.Unlock()
		})
	}
}

func TestPullContainerdStore(t *testing.T) {
	e, sp := newFakeEngine(), newFakeSpace()
	e.info.DriverStatus = [][]string{{"driver-type", "io.containerd.snapshotter.v1"}}
	sp.set(ContainerdRoot, FSStat{Avail: 50 * gib, Size: 100 * gib})
	e.fixedStream(alpine, fixture(t, "pull_containerd_no_totals.jsonl"))
	s, _, _ := newTestService(t, e, sp)
	res, _, err := s.Pull(t.Context(), testUser, "alpine:3.20")
	if err != nil {
		t.Fatal(err)
	}
	st := waitDone(t, s, res.JobID)
	if *st.Outcome != OutcomePulled || st.Bytes.Current != 2097152 || st.Layers.Total != 0 {
		t.Errorf("status = %+v", st)
	}
	if got := strings.Join(sp.opened, ","); got != "/var/lib/docker,"+ContainerdRoot {
		t.Errorf("opened = %q", got)
	}
}

// blockingPull starts a pull whose stream delivers lines from the returned
// channel; it runs inside a synctest bubble.
func blockingPull(t *testing.T, e *fakeEngine, s *Service) (chan<- string, string) {
	t.Helper()
	lines := make(chan string, 512)
	e.stream = func(ctx context.Context) (io.ReadCloser, error) { return &chanStream{ctx: ctx, lines: lines}, nil }
	res, _, err := s.Pull(t.Context(), testUser, "alpine:3.20")
	if err != nil {
		t.Fatal(err)
	}
	return lines, res.JobID
}

func layerLine(id string, total int64) string {
	return fmt.Sprintf(`{"status":"Downloading","progressDetail":{"current":1,"total":%d},"id":"%s"}`, total, id)
}

func TestPullJobLimits(t *testing.T) {
	tests := []struct {
		name  string
		run   func(t *testing.T, lines chan<- string, sp *fakeSpace)
		code  string
		avail uint64 // GiB free at the start; 0 = 20
	}{
		{"size above 10 GiB in the 3rd layer line", func(_ *testing.T, lines chan<- string, _ *fakeSpace) {
			lines <- layerLine("aaaaaaaaaaa1", 4<<30)
			lines <- layerLine("aaaaaaaaaaa2", 4<<30)
			lines <- layerLine("aaaaaaaaaaa3", 4<<30)
		}, CodeSizeLimitExceeded, 100},
		{"growth needs more than available", func(_ *testing.T, lines chan<- string, _ *fakeSpace) {
			// start: avail 20 GiB, R 10 GiB. 4 GiB needs 10+10 (ok), 5 GiB 10+12.5.
			lines <- layerLine("aaaaaaaaaaa1", 4<<30)
			lines <- layerLine("aaaaaaaaaaa2", 1<<30)
		}, CodeInsufficientSpace, 0},
		{"growth within available", func(_ *testing.T, lines chan<- string, _ *fakeSpace) {
			lines <- layerLine("aaaaaaaaaaa1", 4<<30)
		}, "", 0},
		{"live space below reserve", func(_ *testing.T, lines chan<- string, sp *fakeSpace) {
			lines <- layerLine("aaaaaaaaaaa1", 1<<30)
			synctest.Wait()
			sp.set("/var/lib/docker", FSStat{Avail: 9 * gib, Size: 200 * gib})
			time.Sleep(spaceInterval)
		}, CodeInsufficientSpace, 0},
		{"IP-5 consumption without totals", func(_ *testing.T, lines chan<- string, sp *fakeSpace) {
			lines <- `{"status":"Downloading","progressDetail":{"current":1},"id":"sha256:0123456789ab"}`
			synctest.Wait()
			sp.set("/var/lib/docker", FSStat{Avail: 74 * gib, Size: 200 * gib}) // 26 GiB used since the start
			time.Sleep(spaceInterval)
		}, CodeSizeLimitExceeded, 100},
		{"idle 120 s", func(*testing.T, chan<- string, *fakeSpace) {
			time.Sleep(idleTimeout + time.Second)
		}, CodeTimeout, 0},
		{"total 90 min", func(_ *testing.T, lines chan<- string, _ *fakeSpace) {
			for range 50 {
				time.Sleep(110 * time.Second)
				lines <- `{"status":"Waiting","id":"aaaaaaaaaaa1"}`
			}
		}, CodeTimeout, 0},
		{"257 layers", func(_ *testing.T, lines chan<- string, _ *fakeSpace) {
			for i := range 257 {
				lines <- fmt.Sprintf(`{"status":"Pulling fs layer","id":"%012x"}`, i)
			}
		}, CodePullFailed, 0},
		{"line above 64 KiB", func(_ *testing.T, lines chan<- string, _ *fakeSpace) {
			lines <- `{"status":"` + strings.Repeat("x", maxLine) + `"}`
		}, CodePullFailed, 0},
		{"invalid json", func(_ *testing.T, lines chan<- string, _ *fakeSpace) {
			lines <- `{"status":`
		}, CodePullFailed, 0},
		{"user cancel", nil, CodeCancelled, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, sp := newFakeEngine(), newFakeSpace()
				avail := tc.avail
				if avail == 0 {
					avail = 20
				}
				sp.set("/var/lib/docker", FSStat{Avail: avail * gib, Size: 200 * gib})
				s, al, _ := newTestService(t, e, sp)
				lines, id := blockingPull(t, e, s)
				if tc.run != nil {
					tc.run(t, lines, sp)
				}
				synctest.Wait()
				if tc.code == "" || tc.code == CodeCancelled {
					if err := s.Cancel(testUser, id); err != nil {
						t.Fatal(err)
					}
				}
				st := waitDone(t, s, id)
				want := tc.code
				if want == "" {
					want = CodeCancelled
				}
				if st.Code != want {
					t.Fatalf("code = %q, want %q (%+v)", st.Code, want, st)
				}
				if e.pullCtx.Err() == nil {
					t.Error("docker pull context not cancelled")
				}
				end, _ := al.last(OpEnd)
				if end.Code != want {
					t.Errorf("end audit = %+v", end)
				}
			})
		})
	}
}

func TestPullStreamTooLarge(t *testing.T) {
	e := newFakeEngine()
	line := `{"status":"Waiting","id":"aaaaaaaaaaa1","progress":"` + strings.Repeat("x", 60<<10) + `"}` + "\r\n"
	e.fixedStream(alpine, []byte(strings.Repeat(line, (maxStream/len(line))+2)))
	s, _, _ := newTestService(t, e, newFakeSpace())
	res, _, err := s.Pull(t.Context(), testUser, "alpine:3.20")
	if err != nil {
		t.Fatal(err)
	}
	if st := waitDone(t, s, res.JobID); st.Code != CodePullFailed {
		t.Errorf("code = %q, want pull_failed", st.Code)
	}
}

// TestPullErrorClasses checks the classification of errorDetail lines and
// of HTTP errors before the stream; raw text never reaches status or audit.
func TestPullErrorClasses(t *testing.T) {
	tests := []struct {
		text string
		code string
	}{
		{"toomanyrequests: You have reached your pull rate limit", CodeRegistryRateLimited},
		{"manifest unknown", CodeImageNotFound},
		{"pull access denied for x, repository does not exist or may require 'docker login'", CodeImageNotFound},
		{"no matching manifest for linux/amd64 in the manifest list entries", CodePlatformUnavailable},
		{"write /var/lib/docker/tmp/x: no space left on device", CodeInsufficientSpace},
		{"Get https://registry-1.docker.io/v2/: dial tcp: lookup registry-1.docker.io: no such host", CodeRegistryUnreachable},
		{"something else", CodePullFailed},
	}
	for _, tc := range tests {
		for _, mode := range []string{"stream", "http404", "http500"} {
			t.Run(mode+" "+tc.code, func(t *testing.T) {
				e := newFakeEngine()
				raw := "RAWTEXT " + tc.text
				switch mode {
				case "stream":
					data := strings.ReplaceAll(string(fixture(t, "pull_error.jsonl")), "RAW-REGISTRY-TEXT", raw)
					e.fixedStream(alpine, []byte(data))
				default:
					status := map[string]int{"http404": 404, "http500": 500}[mode]
					e.stream = func(context.Context) (io.ReadCloser, error) { return nil, &HTTPError{Status: status, Message: raw} }
				}
				s, al, _ := newTestService(t, e, newFakeSpace())
				res, _, err := s.Pull(t.Context(), testUser, "alpine:3.20")
				if err != nil {
					t.Fatal(err)
				}
				st := waitDone(t, s, res.JobID)
				if st.Code != tc.code || strings.Contains(st.Message, "RAWTEXT") {
					t.Errorf("status = %+v, want %s", st, tc.code)
				}
				for _, ev := range al.all() {
					if strings.Contains(fmt.Sprintf("%+v", ev), "RAWTEXT") {
						t.Errorf("raw text in audit %+v", ev)
					}
				}
			})
		}
	}
}

// TestPullCauseFirst is IP-10: a user cancel wins over an error line that
// would classify as insufficient_space.
func TestPullCauseFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		s, _, _ := newTestService(t, e, newFakeSpace())
		lines, id := blockingPull(t, e, s)
		synctest.Wait()
		// Cancel first, then the remote error arrives in the same window.
		s.mu.Lock()
		j := s.jobs[id]
		s.mu.Unlock()
		j.cancel(errCancelled)
		lines <- `{"errorDetail":{"message":"no space left on device"},"error":"no space left on device"}`
		if st := waitDone(t, s, id); st.Code != CodeCancelled || *st.Outcome != OutcomeCancelled {
			t.Errorf("status = %+v, want cancelled", st)
		}
	})
	if code := causeCodeFor(errCancelled); code != CodeCancelled {
		t.Errorf("causeCode = %q", code)
	}
}

func causeCodeFor(cause error) string {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	return causeCode(ctx)
}

// TestPullShutdown is IP-11: a helper shutdown cancels with code shutdown
// and the end audit record is written before Wait returns.
func TestPullShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		s, al, shutdown := newTestService(t, e, newFakeSpace())
		_, id := blockingPull(t, e, s)
		synctest.Wait()
		shutdown()
		s.Wait()
		end, ok := al.last(OpEnd)
		if !ok || end.Outcome != OutcomeCancelled || end.Code != CodeShutdown || end.JobID != id {
			t.Errorf("end audit = %+v, %v", end, ok)
		}
		if e.pullCtx.Err() == nil {
			t.Error("docker pull context not cancelled on shutdown")
		}
	})
}

// TestPullBusyAndJoin is P-N9; TestPullRate P-N10; foreign access P-N11.
func TestPullBusyJoinRateAndOwnership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		s, al, _ := newTestService(t, e, newFakeSpace())
		_, id := blockingPull(t, e, s)
		synctest.Wait()

		res, created, err := s.Pull(t.Context(), testUser, "docker.io/library/alpine:3.20")
		if err != nil || created || res.JobID != id {
			t.Errorf("same user and ref: %+v %v %v, want join of %s", res, created, err, id)
		}
		if ev, _ := al.last(OpStart); ev.Outcome != "joined" {
			t.Errorf("join audit = %+v", ev)
		}
		if _, _, err := s.Pull(t.Context(), testUser, "nginx:1"); pullErrOf(t, err).Code != CodePullBusy {
			t.Errorf("other ref: %v, want pull_busy", err)
		}
		if _, _, err := s.Pull(t.Context(), testUser, "nginx:2"); pullErrOf(t, err).Code != CodeRateLimited {
			t.Errorf("4th start in a minute: %v, want rate_limited", err)
		} else if pullErrOf(t, err).Status != http.StatusTooManyRequests {
			t.Error("rate limit status")
		}
		if _, _, err := s.Pull(t.Context(), "other", "alpine:3.20"); pullErrOf(t, err).Code != CodePullBusy {
			t.Errorf("other user same ref: %v, want pull_busy", err)
		}
		if _, err := s.Status("other", id); pullErrOf(t, err).Status != 404 {
			t.Errorf("foreign status: %v", err)
		}
		if err := s.Cancel("other", id); pullErrOf(t, err).Status != 404 {
			t.Errorf("foreign cancel: %v", err)
		}
		if _, err := s.Status(testUser, "AAAAAAAAAAAAAAAAAAAAAA"); pullErrOf(t, err).Status != 404 {
			t.Errorf("unknown status: %v", err)
		}
		time.Sleep(rateInterval) // one token back
		if err := s.Cancel(testUser, id); err != nil {
			t.Fatal(err)
		}
		waitDone(t, s, id)
		if err := s.Cancel(testUser, id); err != nil {
			t.Errorf("cancel of a finished job: %v", err)
		}
		if ev, _ := al.last(OpCancel); ev.Outcome != "not_running" {
			t.Errorf("cancel audit = %+v", ev)
		}
		if st, err := s.Status(testUser, id); err != nil || st.Code != CodeCancelled {
			t.Errorf("status after cancel = %+v %v", st, err)
		}
	})
}

func TestPullJobRetention(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		s, _, _ := newTestService(t, e, newFakeSpace())
		var ids []string
		for i := range maxJobsKept + 2 {
			e.images = map[string]Image{}
			e.fixedStream(alpine, fixture(t, "pull_overlay2.jsonl"))
			res, _, err := s.Pull(t.Context(), fmt.Sprint("u", i), "alpine:3.20")
			if err != nil {
				t.Fatal(err)
			}
			s.Wait()
			ids = append(ids, res.JobID)
			time.Sleep(time.Second)
		}
		if _, err := s.Status("u0", ids[0]); err == nil {
			t.Error("oldest job kept beyond 16")
		}
		if _, err := s.Status(fmt.Sprint("u", maxJobsKept+1), ids[maxJobsKept+1]); err != nil {
			t.Errorf("newest job: %v", err)
		}
		time.Sleep(jobsKeptFor + time.Minute)
		if _, err := s.Status(fmt.Sprint("u", maxJobsKept+1), ids[maxJobsKept+1]); err == nil {
			t.Error("job kept beyond one hour")
		}
	})
}

func TestConfig(t *testing.T) {
	regs := []string{"ghcr.io"}
	tests := []struct {
		s    *Service
		want Config
	}{
		{&Service{Registries: &regs}, Config{Enabled: true, Registries: []string{"ghcr.io"}}},
		{&Service{}, Config{Registries: []string{}, Reason: ReasonNotConfigured}},
		{&Service{Registries: &[]string{}}, Config{Registries: []string{}, Reason: ReasonEmpty}},
		{&Service{PolicyRejected: true}, Config{Registries: []string{}, Reason: ReasonUnavailable}},
	}
	for _, tc := range tests {
		got := tc.s.Config()
		if got.Enabled != tc.want.Enabled || got.Reason != tc.want.Reason || strings.Join(got.Registries, ",") != strings.Join(tc.want.Registries, ",") {
			t.Errorf("Config() = %+v, want %+v", got, tc.want)
		}
	}
}

func TestPullNotStarted(t *testing.T) {
	regs := []string{"docker.io"}
	s := &Service{Engine: newFakeEngine(), Space: newFakeSpace(), Registries: &regs, Log: slog.New(slog.DiscardHandler)}
	if _, _, err := s.Pull(t.Context(), testUser, "nginx:1"); pullErrOf(t, err).Code != CodePullUnsupported {
		t.Errorf("Pull before Start: %v", err)
	}
}

// TestPullAfterShutdown is E-2: once the helper context ended, no pull
// starts, so Wait cannot miss a job.
func TestPullAfterShutdown(t *testing.T) {
	e := newFakeEngine()
	s, al, shutdown := newTestService(t, e, newFakeSpace())
	shutdown()
	s.Wait()
	_, _, err := s.Pull(t.Context(), testUser, "alpine:3.20")
	if pe := pullErrOf(t, err); pe.Code != CodePullUnsupported {
		t.Errorf("Pull after shutdown = %v", err)
	}
	if e.createCount() != 0 {
		t.Error("docker pull started after shutdown")
	}
	if ev, _ := al.last(OpStart); ev.Outcome != CodePullUnsupported {
		t.Errorf("audit = %+v", ev)
	}
	if !s.run.TryLock() {
		t.Fatal("pull lock still held")
	}
	s.run.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.jobs) != 0 {
		t.Errorf("jobs registered after shutdown: %d", len(s.jobs))
	}
}
