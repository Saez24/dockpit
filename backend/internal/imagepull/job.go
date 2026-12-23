package imagepull

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Job timings (spec §6.2, §6.3).
const (
	totalTimeout  = 90 * time.Minute
	idleTimeout   = 120 * time.Second
	spaceInterval = 2 * time.Second
	verifyTimeout = 15 * time.Second
)

// Own cancellation causes. context.Cause decides the code before any
// error text is classified (IP-10).
var (
	errCancelled         = errors.New("pull cancelled by user")
	errShutdown          = errors.New("helper shutting down")
	errSizeLimit         = errors.New("pull size limit exceeded")
	errInsufficientSpace = errors.New("insufficient space for docker")
	errTimeout           = errors.New("pull timed out")
	errBadStream         = errors.New("invalid pull stream")
	errJobEnded          = errors.New("pull job ended")
)

// causeCode maps an own cancellation cause to its code, or "".
func causeCode(ctx context.Context) string {
	if ctx.Err() == nil {
		return ""
	}
	cause := context.Cause(ctx)
	for err, code := range map[error]string{
		errCancelled: CodeCancelled, errShutdown: CodeShutdown, errSizeLimit: CodeSizeLimitExceeded,
		errInsufficientSpace: CodeInsufficientSpace, errTimeout: CodeTimeout, errBadStream: CodePullFailed,
	} {
		if errors.Is(cause, err) {
			return code
		}
	}
	return CodePullFailed
}

// job is one running pull, owned by its goroutine. status is guarded by
// Service.mu.
type job struct {
	id           string
	user         string
	ref          dockeredit.PullRef
	platform     [2]string // Os, Arch from GET /version
	space        []*watched
	started      time.Time
	ctx          context.Context
	cancel       context.CancelCauseFunc
	stopShutdown func() bool
	status       *Status
	done         time.Time
	// finished is closed once the job ended and released the pull lock.
	finished chan struct{}
	// auth is the registry login of the pull; with one, no remote text is
	// ever logged (UR-11).
	auth registryauth.Auth
}

// result is the end state of a job.
type result struct {
	code         string
	imageID      string
	repoDigest   string
	platformKept bool
}

// runJob drives a job to its end state, audits it and releases the pull
// lock there.
func (s *Service) runJob(j *job) {
	defer close(j.finished) // after the unlock: a follow-up pull can start
	defer s.run.Unlock()
	defer closeAll(j.space)
	defer j.stopShutdown()
	defer j.cancel(errJobEnded) // closes the Docker connection in every case

	total := time.AfterFunc(totalTimeout, func() { j.cancel(errTimeout) })
	defer total.Stop()
	var wg sync.WaitGroup
	monitorDone := make(chan struct{})
	wg.Go(func() { s.monitor(j, monitorDone) })

	res := s.pull(j)
	close(monitorDone)
	wg.Wait()

	// Proof of origin for the update check (registry spec §6.4): the digest of
	// the image this pull loaded. Recorded before the outcome is visible.
	if res.code == CodePulled && res.repoDigest != "" && s.Pulled != nil {
		s.Pulled(res.repoDigest)
	}

	outcome := OutcomeFailed
	switch res.code {
	case CodePulled:
		outcome = OutcomePulled
	case CodeCancelled, CodeShutdown:
		outcome = OutcomeCancelled
	}
	msg := Messages[res.code]
	if res.platformKept {
		msg += msgPlatformKept
	}
	now := s.now()
	var bytesTotal int64
	var layers int
	s.mu.Lock()
	st := j.status
	st.Phase, st.Outcome, st.Message, st.UpdatedAt = PhaseDone, &outcome, msg, now.UTC()
	if outcome != OutcomePulled {
		st.Code = res.code
	}
	if res.imageID != "" {
		id, rd := res.imageID, res.repoDigest
		st.ImageID, st.RepoDigest = &id, &rd
	}
	bytesTotal, layers = st.Bytes.Total, st.Layers.Total
	j.done = now
	s.mu.Unlock()

	s.audit(AuditEvent{
		Operation: OpEnd, Outcome: outcome, Code: res.code, User: j.user, JobID: j.id, Ref: j.ref.Canonical,
		Registry: j.ref.Domain, PinnedByDigest: j.ref.PinnedByDigest, ImageID: res.imageID, RepoDigest: res.repoDigest,
		BytesTotal: bytesTotal, Layers: layers, DurationMS: time.Since(j.started).Milliseconds(),
		Credential: !j.auth.IsZero(),
	})
}

// monitor measures the file systems every 2 s until done or the job ends
// (spec §6.3, IP-5).
func (s *Service) monitor(j *job, done <-chan struct{}) {
	tick := time.NewTicker(spaceInterval)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-j.ctx.Done():
			return
		case <-tick.C:
			if err := liveCheck(j.space); err != nil {
				s.log().Warn("image pull stopped by space check", "job", j.id, "error", err)
				if errors.Is(err, errSizeLimit) {
					j.cancel(errSizeLimit)
				} else {
					j.cancel(errInsufficientSpace)
				}
				return
			}
		}
	}
}

// pull calls Docker, follows the stream and verifies the result.
func (s *Service) pull(j *job) result {
	ctx := j.ctx
	body, err := s.Engine.ImageCreate(ctx, j.ref.FromImage, j.ref.DockerTag, j.auth.Header)
	if err != nil {
		if code := causeCode(ctx); code != "" {
			return result{code: code}
		}
		var he *HTTPError
		if errors.As(err, &he) {
			code := s.remoteCode(j, he.Status, he.Message)
			s.logRemote(j, code, he.Status, he.Message)
			return result{code: code}
		}
		if errors.Is(err, ErrUnsafeParam) {
			s.log().Error("image pull: unsafe docker parameter (programming error)", "job", j.id)
			return result{code: CodePullFailed}
		}
		s.warn(j, "image pull: docker call failed", err)
		return result{code: CodePullFailed}
	}
	defer body.Close() // the job context is cancelled afterwards anyway

	if code := s.follow(j, body); code != "" {
		return result{code: code}
	}
	return s.verify(j)
}

// follow reads the stream until it ends. It returns "" for a stream that
// ended without error, otherwise the job code.
func (s *Service) follow(j *job, body io.Reader) string {
	ctx := j.ctx
	idle := time.AfterFunc(idleTimeout, func() { j.cancel(errTimeout) })
	defer idle.Stop()
	sc := bufio.NewScanner(&capReader{r: body, left: maxStream})
	sc.Buffer(make([]byte, 0, 4<<10), maxLine)
	var tr tracker
	for sc.Scan() {
		if code := causeCode(ctx); code != "" {
			return code
		}
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		l, err := ParsePullLine(line)
		if err != nil {
			s.warn(j, "image pull: invalid stream line", err)
			j.cancel(errBadStream)
			return CodePullFailed
		}
		idle.Reset(idleTimeout)
		if msg := l.ErrorText(); msg != "" {
			if code := causeCode(ctx); code != "" {
				return code // own cause first (IP-10)
			}
			code := s.remoteCode(j, 200, msg)
			s.logRemote(j, code, 200, msg)
			return code
		}
		grew, err := tr.apply(l)
		if err != nil {
			s.log().Warn("image pull: stream limit", "job", j.id, "error", err)
			j.cancel(errBadStream)
			return CodePullFailed
		}
		if grew {
			switch {
			case tr.sumTotal > maxPullBytes:
				j.cancel(errSizeLimit)
				return CodeSizeLimitExceeded
			case !growthOK(j.space, tr.sumTotal):
				j.cancel(errInsufficientSpace)
				return CodeInsufficientSpace
			}
		}
		phase, b, ls := tr.progress()
		now := s.now().UTC()
		s.mu.Lock()
		j.status.Phase, j.status.Bytes, j.status.Layers, j.status.UpdatedAt = phase, b, ls, now
		s.mu.Unlock()
	}
	if code := causeCode(ctx); code != "" {
		return code
	}
	if err := sc.Err(); err != nil {
		s.warn(j, "image pull: stream read failed", err)
		j.cancel(errBadStream)
		return CodePullFailed
	}
	return ""
}

// verify checks the pulled image (spec §6.5).
func (s *Service) verify(j *job) result {
	s.mu.Lock()
	j.status.Phase, j.status.UpdatedAt = PhaseVerifying, s.now().UTC()
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(j.ctx, verifyTimeout)
	defer cancel()
	img, err := s.Engine.ImageInspect(ctx, j.ref.Canonical)
	if code := causeCode(j.ctx); code != "" {
		return result{code: code}
	}
	if err != nil || !reImageID.MatchString(img.ID) {
		s.warn(j, "image pull: verify failed", err)
		return result{code: CodeVerifyFailed}
	}
	if img.Os != j.platform[0] || img.Architecture != j.platform[1] {
		if j.auth.IsZero() {
			s.log().Warn("image pull: wrong platform", "job", j.id, "os", sanitize(img.Os), "arch", sanitize(img.Architecture))
		} else {
			s.log().Warn("image pull: wrong platform", "job", j.id)
		}
		return result{code: CodePlatformUnavailable, platformKept: true}
	}
	repoDigest := ""
	for _, rd := range img.RepoDigests {
		p, code := dockeredit.ParsePullRef(rd)
		if code != "" || p.FromImage != j.ref.FromImage || p.Digest == "" {
			continue
		}
		if j.ref.Digest != "" && p.Digest != j.ref.Digest {
			continue
		}
		repoDigest = p.FromImage + "@" + p.Digest
		break
	}
	if j.ref.Digest != "" && repoDigest == "" {
		s.log().Warn("image pull: digest not in RepoDigests", "job", j.id)
		return result{code: CodeVerifyFailed}
	}
	return result{code: CodePulled, imageID: img.ID, repoDigest: repoDigest}
}

// remoteCode classifies a remote error. With a credential a refusal is checked
// against the login itself: only a login that is not accepted pauses the
// registry, otherwise the image is missing or out of reach (S-12).
func (s *Service) remoteCode(j *job, status int, msg string) string {
	code := classify(msg)
	if j.auth.IsZero() || code == CodeRegistryRateLimited || !registryauth.Denied(status, msg) {
		return code
	}
	if s.Credentials.Refused(j.ctx, j.auth) {
		return CodeRegistryAuthFailed
	}
	return CodeImageNotFound
}

// warn logs a failed step of a pull. With a credential the error is left out:
// it can quote what a registry sent back (UR-11).
func (s *Service) warn(j *job, msg string, err error) {
	if !j.auth.IsZero() {
		s.log().Warn(msg, "job", j.id)
		return
	}
	s.log().Warn(msg, "job", j.id, "error", err)
}

// Classify maps a registry or daemon error text to a job code (spec §6.4).
// The text itself must not leave the helper log.
func Classify(msg string) string { return classify(msg) }

// classify maps a registry or daemon error text to a code (spec §6.4). It
// is only used when no own cancellation cause exists (IP-10).
func classify(msg string) string {
	m := strings.ToLower(msg)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(m, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("toomanyrequests", "rate limit"):
		return CodeRegistryRateLimited
	case has("manifest unknown", "not found", "pull access denied", "repository does not exist", "unauthorized", "denied"):
		return CodeImageNotFound
	case has("no matching manifest", "platform"):
		return CodePlatformUnavailable
	case has("no space left on device"):
		return CodeInsufficientSpace
	case has("dial tcp", "i/o timeout", "tls:", "connection refused", "no such host", "temporary failure in name resolution", "context deadline"):
		return CodeRegistryUnreachable
	}
	return CodePullFailed
}

// logRemote writes the classified remote error to the helper log: raw
// text cut to 512 bytes, control and non-ASCII bytes replaced (spec §6.4).
// With a credential only code and status are logged: a registry can mirror
// the token in its error text (UR-11).
func (s *Service) logRemote(j *job, code string, status int, msg string) {
	if !j.auth.IsZero() {
		s.log().Warn("image pull failed", "job", j.id, "code", code, "ref", j.ref.Canonical, "status", status)
		return
	}
	s.log().Warn("image pull failed", "job", j.id, "code", code, "ref", j.ref.Canonical, "status", status, "detail", sanitize(msg))
}

// sanitize cuts s to 512 bytes and replaces control and non-ASCII bytes
// with "?" (log injection by a malicious registry).
func sanitize(s string) string {
	if len(s) > 512 {
		s = s[:512]
	}
	b := []byte(s)
	for i, c := range b {
		if c < 0x20 || c >= 0x7f {
			b[i] = '?'
		}
	}
	return string(b)
}

// errStreamTooLarge reports a stream above maxStream bytes.
var errStreamTooLarge = fmt.Errorf("pull stream larger than %d bytes", maxStream)

// capReader passes at most left bytes and fails with errStreamTooLarge if
// the stream has more.
type capReader struct {
	r    io.Reader
	left int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		if n, err := c.r.Read(one[:]); n == 0 && err != nil {
			return 0, err // io.EOF exactly at the limit is fine
		}
		return 0, errStreamTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}
