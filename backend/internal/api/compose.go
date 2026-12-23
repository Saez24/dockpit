package api

import (
	"errors"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os/user"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
)

// Routes of the stacks with Docker Compose (docs/specs/stack-compose.md §4).
// dockpitd touches no file and no Docker socket: it checks the form of the
// request, forwards a newly serialised body and projects every helper answer.

func (s *Server) registerComposeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/docker/compose", s.composeList)
	route := func(pattern, op string, handle composeHandler) {
		mux.Handle(pattern, s.composeRoute(op, handle))
	}
	route("GET /api/docker/compose/{name}", compose.OpGet, s.composeGet)
	route("POST /api/docker/compose/{name}", compose.OpRegister, s.composeRegister)
	route("PUT /api/docker/compose/{name}", compose.OpSave, s.composeSave)
	route("PUT /api/docker/compose/{name}/vars", compose.OpVarsSave, s.composeVarsSave)
	route("POST /api/docker/compose/{name}/vars/reveal", compose.OpVarsReveal, s.composeReveal)
	route("POST /api/docker/compose/{name}/vars/import", compose.OpVarsImport, s.composeImport)
	route("POST /api/docker/compose/{name}/check", compose.OpCheck, s.composeCheck)
	route("POST /api/docker/compose/{name}/deploy", compose.OpDeploy, s.composeDeploy)
	route("POST /api/docker/compose/{name}/networks", compose.OpNetworkCreate, s.composeNetworkCreate)
	route("POST /api/docker/compose/{name}/volumes", compose.OpVolumeCreate, s.composeVolumeCreate)
	route("POST /api/docker/compose/{name}/stop", compose.OpStop, s.composeStop)
	route("POST /api/docker/compose/{name}/start", compose.OpStart, s.composeStart)
	route("POST /api/docker/compose/{name}/remove/preview", compose.OpRemovePreview, s.composeRemovePreview)
	route("POST /api/docker/compose/{name}/remove", compose.OpRemove, s.composeRemove)
	route("DELETE /api/docker/compose/{name}", compose.OpUnregister, s.composeUnregister)
	mux.HandleFunc("GET /api/docker/compose-jobs/{jobId}", s.composeJob)
	mux.Handle("POST /api/docker/compose-jobs/{jobId}/cancel", s.composeCancel())
}

// composeRequest is one request behind the elevation gate. A handler writes
// the answer and returns nil, or returns an error.
type composeRequest struct {
	w     http.ResponseWriter
	r     *http.Request
	name  string
	token string
	ev    *compose.AuditEvent
	// recorded is set once the event is written already (vars.reveal).
	recorded bool
}

type composeHandler func(*composeRequest) error

// errComposeRequest ends a request that was answered already as invalid.
var errComposeRequest = errors.New("invalid compose request")

// composeRoute applies the elevation gate and writes one audit event per
// request.
func (s *Server) composeRoute(op string, handle composeHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := compose.AuditEvent{Operation: op, User: auth.UserFrom(r.Context()), Outcome: compose.OutcomeDenied}
		name := r.PathValue("name")
		if compose.ValidName(name) {
			ev.Stack = name
		}
		ran, recorded := false, false
		s.auth.RequireElevated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ran, ev.Outcome = true, compose.OutcomeSuccess
			switch {
			case !compose.ValidName(name):
				ev.Outcome = compose.OutcomeInvalid
				httpjson.Error(w, http.StatusNotFound, compose.CodeNotFound)
			case s.edit == nil:
				ev.Outcome = compose.OutcomeUnavailable
				httpjson.Error(w, http.StatusServiceUnavailable, compose.CodeUnavailable)
			default:
				c := &composeRequest{w: w, r: r, name: name, token: auth.ElevationTokenFrom(r.Context()), ev: &ev}
				if err := handle(c); err != nil {
					s.composeFailure(w, r, &ev, err)
				}
				recorded = c.recorded
			}
		})).ServeHTTP(w, r)
		if !ran {
			ev.Operation = compose.OpDenied
		}
		if !recorded {
			s.audit.Compose(r, ev)
		}
	})
}

// composeList is readable with a session; polling is not audited.
func (s *Server) composeList(w http.ResponseWriter, r *http.Request) {
	ev := compose.AuditEvent{User: auth.UserFrom(r.Context())}
	if s.edit == nil {
		httpjson.Error(w, http.StatusServiceUnavailable, compose.CodeUnavailable)
		return
	}
	var out compose.ListResult
	err := s.edit.ComposeList(r.Context(), &out)
	if err == nil {
		err = checkComposeList(&out)
	}
	if err != nil {
		s.composeFailure(w, r, &ev, err)
		return
	}
	out.Home = composeHome(ev.User)
	writeComposeJSON(w, out)
}

// composeHome is the home of user if stacks can live there, else "". It only
// feeds the folder suggestion of the UI; the helper judges every folder.
func composeHome(name string) string {
	u, err := user.Lookup(name)
	if err != nil || u.Uid == "0" || !printableDir(u.HomeDir) || path.Clean(u.HomeDir) != u.HomeDir {
		return ""
	}
	return u.HomeDir
}

func (s *Server) composeNetworkCreate(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxNetworkBody, compose.DecodeNetworkCreate)
	if err != nil {
		return err
	}
	if req.Driver == compose.DriverBridge || req.Driver == compose.DriverMacvlan {
		c.ev.Driver = req.Driver
	}
	if compose.ValidInterface(req.Parent) {
		c.ev.Parent = req.Parent
	}
	if p, err := netip.ParsePrefix(req.Subnet); err == nil {
		c.ev.Subnet = p.String()
	}
	if g, err := netip.ParseAddr(req.Gateway); err == nil && g.Zone() == "" {
		c.ev.Gateway = g.String()
	}
	if p, err := netip.ParsePrefix(req.IPRange); err == nil {
		c.ev.IPRange = p.String()
	}
	// Recorded also if the helper refuses or does not answer.
	if compose.ValidNetworkName(req.Network) {
		c.ev.Networks = []string{req.Network}
	}
	var out compose.NetworkResult
	if err := s.edit.ComposeNetworkCreate(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	if out.Network != req.Network || !shortText(out.Network) {
		return errComposeProjection
	}
	writeComposeJSON(c.w, out)
	return nil
}

func (s *Server) composeVolumeCreate(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxVolumeBody, compose.DecodeVolumeCreate)
	if err != nil {
		return err
	}
	if compose.ValidVolumeName(req.Volume) {
		c.ev.Volumes = []string{req.Volume}
	}
	var out compose.VolumeResult
	if err := s.edit.ComposeVolumeCreate(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	if out.Volume != req.Volume || !shortText(out.Volume) {
		return errComposeProjection
	}
	writeComposeJSON(c.w, out)
	return nil
}

// composeBody checks the media type and decodes the body. It is read only
// behind the elevation gate, so the larger limit is safe.
func composeBody[T any](s *Server, c *composeRequest, limit int64, decode func(io.Reader) (T, error)) (T, error) {
	var none T
	mt, _, err := mime.ParseMediaType(c.r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		c.ev.Outcome = compose.OutcomeInvalid
		httpjson.Error(c.w, http.StatusUnsupportedMediaType, compose.CodeBadRequest)
		return none, errComposeRequest
	}
	if limit > compose.MaxSmallBody {
		release, ok := s.acquireLargeBody()
		if !ok {
			return none, &compose.Error{Code: compose.CodeRateLimited, RetryAfter: 2}
		}
		defer release()
	}
	v, err := decode(largeBody(c.w, c.r, limit+1))
	if err != nil {
		return none, err
	}
	return v, nil
}

func (s *Server) composeGet(c *composeRequest) error {
	var out compose.GetResult
	if err := s.edit.ComposeGet(c.r.Context(), c.name, c.token, &out); err != nil {
		return err
	}
	if err := checkComposeGet(&out, c.name); err != nil {
		return err
	}
	c.ev.Dir, c.ev.File, c.ev.Revision = out.Dir, out.File, out.Revision
	writeComposeJSON(c.w, out)
	return nil
}

func (s *Server) composeRegister(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxFileBody, compose.DecodeRegister)
	if err != nil {
		return err
	}
	if printableDir(req.Dir) && compose.ValidFile(req.File) {
		c.ev.Dir, c.ev.File = req.Dir, req.File
	}
	var out compose.RevisionResult
	if err := s.edit.ComposeRegister(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	return writeComposeRevision(c, out)
}

func (s *Server) composeSave(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxFileBody, compose.DecodeSave)
	if err != nil {
		return err
	}
	c.ev.BaseRevision = req.BaseRevision
	var out compose.RevisionResult
	if err := s.edit.ComposeSave(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	return writeComposeRevision(c, out)
}

func writeComposeRevision(c *composeRequest, out compose.RevisionResult) error {
	if !compose.ValidRevision(out.Revision) {
		return errComposeProjection
	}
	c.ev.Revision = out.Revision
	writeComposeJSON(c.w, out)
	return nil
}

func (s *Server) composeVarsSave(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxVarsBody, compose.DecodeVarsSave)
	if err != nil {
		return err
	}
	// Both audit sides name what was asked for, also if it fails.
	if validKeys(slices.Collect(maps.Keys(req.Set))) && validKeys(req.Delete) {
		c.ev.Vars, c.ev.Removed = slices.Sorted(maps.Keys(req.Set)), slices.Sorted(slices.Values(req.Delete))
	}
	var out compose.VarsResult
	if err := s.edit.ComposeVarsSave(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	if !validNames(out.Variables) || !validVarsRevision(out.VarsRevision) {
		return errComposeProjection
	}
	writeComposeJSON(c.w, out)
	return nil
}

func (s *Server) composeReveal(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxSmallBody, compose.DecodeReveal)
	if err != nil {
		return err
	}
	if compose.ValidKeyForm(req.Key) {
		c.ev.Vars = []string{req.Key}
	}
	var out compose.RevealResult
	if err := s.edit.ComposeReveal(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	if !compose.ValidValue(out.Value) {
		return errComposeProjection
	}
	// Recorded before the value leaves; without a record there is no value.
	done := *c.ev
	done.Outcome = compose.OutcomeSuccess
	if err := s.audit.ComposeSync(c.r, done); err != nil {
		return &compose.Error{Code: compose.CodeInternal, Err: err}
	}
	c.recorded = true
	writeComposeJSON(c.w, out)
	return nil
}

func (s *Server) composeImport(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxSmallBody, compose.DecodeImport)
	if err != nil {
		return err
	}
	var out compose.ImportResult
	if err := s.edit.ComposeImport(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	if err := checkComposeImport(&out); err != nil {
		return err
	}
	c.ev.Vars, c.ev.Skipped = out.Imported, len(out.Skipped)
	writeComposeJSON(c.w, out)
	return nil
}

func writeComposeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Cache-Control", "no-store")
	httpjson.Write(w, http.StatusOK, v)
}

func validKeys(names []string) bool {
	return len(names) <= maxComposeVars &&
		!slices.ContainsFunc(names, func(k string) bool { return !compose.ValidKeyForm(k) })
}

func (s *Server) composeCheck(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxCheckBody, compose.DecodeCheck)
	if err != nil {
		return err
	}
	c.ev.Source, c.ev.Pull, c.ev.Profiles, c.ev.Services = req.Source, req.Pull, req.Profiles, req.Services
	// The check outlasts the server's WriteTimeout; an unsupported writer keeps
	// the server deadline.
	_ = http.NewResponseController(c.w).SetWriteDeadline(time.Now().Add(helperapi.ComposeCheckTimeout + 5*time.Second))
	start := time.Now()
	defer func() { c.ev.DurationMS = time.Since(start).Milliseconds() }()
	var out compose.CheckResult
	if err := s.edit.ComposeCheck(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	if err := checkComposeCheck(&out, req); err != nil {
		return err
	}
	auditCheck(c.ev, &out)
	writeComposeJSON(c.w, out)
	return nil
}

// ---- Failures ----

type composeErrorBody struct {
	Error  httpjson.Code `json:"error"`
	Reason string        `json:"reason,omitempty"`
	Key    string        `json:"key,omitempty"`
	// Findings and ComposeOutput belong to compose_invalid.
	Findings      []compose.Finding `json:"findings,omitempty"`
	ComposeOutput string            `json:"composeOutput,omitempty"`
}

// composeAllowed is the whitelist of status, code and outcome.
var composeAllowed = map[string]struct {
	status  int
	outcome string
}{
	compose.CodeBadRequest:       {http.StatusBadRequest, compose.OutcomeInvalid},
	compose.CodeInvalidInput:     {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeElevation:        {http.StatusForbidden, compose.OutcomeDenied},
	compose.CodeNotFound:         {http.StatusNotFound, compose.OutcomeInvalid},
	compose.CodeExists:           {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeRevision:         {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeStorage:          {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeLimit:            {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeUnavailableStack: {http.StatusServiceUnavailable, compose.OutcomeUnavailable},
	compose.CodeBusy:             {http.StatusConflict, compose.OutcomeBusy},
	compose.CodeRateLimited:      {http.StatusTooManyRequests, compose.OutcomeRateLimited},
	compose.CodeInternal:         {http.StatusInternalServerError, compose.OutcomeFailed},
	compose.CodeUnavailable:      {http.StatusServiceUnavailable, compose.OutcomeUnavailable},
	compose.CodeFileUnreadable:   {http.StatusForbidden, compose.OutcomeDenied},
	compose.CodeFileReadonly:     {http.StatusForbidden, compose.OutcomeDenied},
	compose.CodeOwnerChanged:     {http.StatusForbidden, compose.OutcomeDenied},
	compose.CodeFileMissing:      {http.StatusNotFound, compose.OutcomeInvalid},
	compose.CodeFileExists:       {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeFileInvalid:      {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeDirInvalid:       {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeVariable:         {http.StatusUnprocessableEntity, compose.OutcomeInvalid},

	compose.CodeInvalid:              {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodePreviousUnavailable:  {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeConflict:             {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeDockerUnavailable:    {http.StatusServiceUnavailable, compose.OutcomeUnavailable},
	compose.CodeTooManyConfirmations: {http.StatusTooManyRequests, compose.OutcomeRateLimited},
	compose.CodeAckRequired:          {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeAPISocketCredentials: {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeDenied:               {http.StatusForbidden, compose.OutcomeDenied},
	compose.CodeJobNotFound:          {http.StatusNotFound, compose.OutcomeInvalid},
	compose.CodeNoChanges:            {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
}

// composeReasons lists the reasons a code may carry; "" is allowed for the
// codes without an entry here and for those listing it.
var composeReasons = map[string]map[string]bool{
	compose.CodeInvalidInput: setOf(compose.ReasonName, compose.ReasonDriver, compose.ReasonParent,
		compose.ReasonSubnet, compose.ReasonGateway, compose.ReasonIPRange, compose.ReasonOverlap),
	compose.CodeConflict: setOf("", compose.ReasonExists, compose.ReasonResources),
	compose.CodeUnavailable: setOf(compose.ReasonMissing, compose.ReasonUntrusted, compose.ReasonOutdated,
		compose.ReasonDBus, compose.ReasonDockerSocket),
	compose.CodeFileMissing:    setOf("", compose.ReasonDotenv),
	compose.CodeFileUnreadable: setOf("", compose.ReasonAccount),
	compose.CodeFileReadonly:   setOf("", compose.ReasonAccount, compose.ReasonOwner),
	compose.CodeDirInvalid: setOf(compose.ReasonForm, compose.ReasonOutsideHome, compose.ReasonHidden,
		compose.ReasonSymlink, compose.ReasonNotDirectory, compose.ReasonInUse),
	compose.CodeVariable: setOf(compose.ReasonName, compose.ReasonReserved, compose.ReasonValue,
		compose.ReasonLimit, compose.ReasonUnknown),
}

// composeFailure maps an error of the helper client, of a decoder or of the
// projection to the public answer.
func (s *Server) composeFailure(w http.ResponseWriter, r *http.Request, ev *compose.AuditEvent, err error) {
	var (
		failure *helperapi.ComposeFailure
		local   *compose.Error
		body    composeErrorBody
		retry   int
		unknown bool
	)
	switch {
	case errors.Is(err, errComposeRequest):
		return
	case errors.As(err, &local):
		body = composeErrorBody{Error: httpjson.Code(local.Code)}
		retry = local.RetryAfter
		if local.Code == compose.CodeInternal {
			s.log.ErrorContext(r.Context(), "compose", "err", local.Err)
		}
	case errors.Is(err, helperapi.ErrEditUnavailable):
		ev.Outcome = compose.OutcomeUnavailable
		// Anything but a failed connect may have reached the helper.
		if op, ok := errors.AsType[*net.OpError](err); writes(ev.Operation) && !(ok && op.Op == "dial") {
			ev.Outcome = compose.OutcomeUnknown
		}
		s.log.WarnContext(r.Context(), "compose helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	case errors.As(err, &failure) && failure.RouteMissing:
		body = composeErrorBody{Error: compose.CodeUnavailable}
	case errors.As(err, &failure):
		allowed, ok := composeAllowed[failure.Code]
		reasons := composeReasons[failure.Code]
		if !ok || allowed.status != failure.Status ||
			reasons == nil && failure.Reason != "" || reasons != nil && !reasons[failure.Reason] ||
			failure.Key != "" && (failure.Code != compose.CodeVariable || !compose.ValidKeyForm(failure.Key)) {
			s.composeRejected(w, r, ev)
			return
		}
		if failure.Code != compose.CodeInvalid && (failure.Findings != nil || failure.Output != "") ||
			!validFindings(failure.Findings) || len(failure.Output) > compose.MaxComposeOutput {
			s.composeRejected(w, r, ev)
			return
		}
		body = composeErrorBody{Error: httpjson.Code(failure.Code), Reason: failure.Reason, Key: failure.Key,
			Findings: failure.Findings, ComposeOutput: failure.Output}
		retry, unknown = failure.RetryAfter, failure.Unknown
	default:
		s.composeRejected(w, r, ev)
		return
	}
	code := string(body.Error)
	allowed := composeAllowed[code]
	ev.Outcome, ev.Reason = allowed.outcome, body.Reason
	if unknown && writes(ev.Operation) {
		ev.Outcome = compose.OutcomeUnknown
	}
	for _, f := range body.Findings {
		ev.Findings = append(ev.Findings, f.Code)
	}
	switch code {
	case compose.CodeElevation:
		s.auth.RejectElevation(r.Context())
	case compose.CodeRateLimited, compose.CodeBusy, compose.CodeTooManyConfirmations:
		w.Header().Set("Retry-After", strconv.Itoa(min(max(retry, 1), 60)))
	}
	w.Header().Set("Cache-Control", "no-store")
	httpjson.Write(w, allowed.status, body)
}

// writes reports whether the operation changes files, variables or Docker.
func writes(op string) bool {
	return op == compose.OpRegister || op == compose.OpSave || op == compose.OpVarsSave || op == compose.OpVarsImport ||
		op == compose.OpDeploy || op == compose.OpJobCancel || op == compose.OpNetworkCreate ||
		op == compose.OpVolumeCreate || op == compose.OpStop || op == compose.OpStart || op == compose.OpRemove ||
		op == compose.OpUnregister
}

func (s *Server) composeRejected(w http.ResponseWriter, r *http.Request, ev *compose.AuditEvent) {
	ev.Outcome = compose.OutcomeFailed
	// The helper answered something unusable after the change was asked for.
	if writes(ev.Operation) {
		ev.Outcome = compose.OutcomeUnknown
	}
	s.log.WarnContext(r.Context(), "helper compose answer rejected")
	httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
}

// ---- Projection ----

var errComposeProjection = errors.New("helper compose answer rejected")

var (
	reComposeVersion = regexp.MustCompile(`^(v?\d{1,6}\.\d{1,6}\.\d{1,6}([+~-][0-9A-Za-z.+~-]*)?)?$`)
	reComposeForeign = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)
	reVarsRevision   = regexp.MustCompile(`^([A-Za-z0-9_-]{22})?$`)
)

const (
	maxComposeProjects = 64 + 200
	maxComposeCount    = 100_000
	maxComposeVars     = 128
	maxComposeSkipped  = 200
)

func validVarsRevision(s string) bool { return reVarsRevision.MatchString(s) }

func validNames(names []string) bool {
	return names != nil && len(names) <= maxComposeVars &&
		!slices.ContainsFunc(names, func(k string) bool { return !compose.ValidKeyForm(k) || compose.ReservedKey(k) })
}

// printableDir reports whether dir has the form of a project folder below
// /home.
func printableDir(dir string) bool {
	return len(dir) <= 4096 && utf8.ValidString(dir) && strings.HasPrefix(dir, "/home/") &&
		!strings.ContainsFunc(dir, unicode.IsControl)
}

var (
	composeStates = setOf(compose.StateNotDeployed, compose.StateRunning, compose.StatePartial,
		compose.StateStopped, compose.StateUnknown)
	composeFileStates = setOf(compose.FileOK, compose.FileMissing, compose.FileOwnerChanged, compose.FileStorageInvalid)
	composeReadonly   = setOf("", compose.ReadonlyNotOwner, compose.ReadonlyOwnerChanged, compose.ReadonlyAccount)
	composeSkipped    = setOf(compose.SkipSyntax, compose.SkipInterpolation, compose.SkipReserved, compose.SkipValue,
		compose.SkipExists, compose.SkipLimit)
)

func validAvailability(a compose.Availability) bool {
	return a.MinVersion == compose.MinVersion && reComposeVersion.MatchString(a.Version) && len(a.Version) <= 128 &&
		(a.OK && a.Reason == "" || !a.OK && composeReasons[compose.CodeUnavailable][a.Reason])
}

func checkComposeList(out *compose.ListResult) error {
	if !validAvailability(out.Availability) || out.Home != "" || out.Projects == nil || len(out.Projects) > maxComposeProjects {
		return errComposeProjection
	}
	for _, p := range out.Projects {
		counts := p.Containers.Total >= 0 && p.Containers.Total <= maxComposeCount && p.Containers.Running >= 0 &&
			p.Containers.Running <= p.Containers.Total && p.ForeignContainers >= 0 && p.ForeignContainers <= maxComposeCount
		ok := counts && composeStates[p.State] && compose.ValidOutcome(p.LastOutcome) &&
			(p.Registered || p.LastOutcome == "")
		switch {
		case !p.Registered:
			ok = ok && reComposeForeign.MatchString(p.Name) && p.Adoptable == compose.ValidName(p.Name) &&
				p.Dir == "" && p.File == "" && p.Owner == "" && p.FileState == ""
		case p.FileState == compose.FileStorageInvalid:
			ok = ok && compose.ValidName(p.Name) && !p.Adoptable && p.Dir == "" && p.File == "" && p.Owner == ""
		default:
			ok = ok && compose.ValidName(p.Name) && !p.Adoptable && composeFileStates[p.FileState] &&
				printableDir(p.Dir) && compose.ValidFile(p.File) && validFolderOwner(p.Owner)
		}
		if !ok {
			return errComposeProjection
		}
	}
	return nil
}

func checkComposeGet(out *compose.GetResult, name string) error {
	ok := out.Name == name && printableDir(out.Dir) && compose.ValidFile(out.File) && validFolderOwner(out.Owner) &&
		len(out.YAML) <= compose.MaxYAML && utf8.ValidString(out.YAML) &&
		(out.Revision == "" && out.YAML == "" || compose.ValidRevision(out.Revision)) &&
		composeFileStates[out.FileState] && out.FileState != compose.FileStorageInvalid &&
		composeReadonly[out.ReadonlyReason] && !(out.Writable && out.ReadonlyReason != "") &&
		validProfileList(out.Profiles) && validNames(out.Variables) &&
		validVarsRevision(out.VarsRevision) && compose.ValidOutcome(out.LastOutcome) &&
		(out.LastJobID == "" || compose.ValidJobID(out.LastJobID)) && validDeployed(out.Deployed)
	if !ok {
		return errComposeProjection
	}
	return nil
}

func validProfileList(list []string) bool {
	return list != nil && len(list) <= maxComposeList &&
		!slices.ContainsFunc(list, func(p string) bool { return !compose.ValidProfile(p) })
}

func validDeployed(d *compose.DeployedInfo) bool {
	return d == nil || !d.At.IsZero() && validFolderOwner(d.By) && compose.ValidRevision(d.Revision) &&
		validVarsRevision(d.VarsRevision) && validProfileList(d.Profiles)
}

func checkComposeImport(out *compose.ImportResult) error {
	if !validNames(out.Imported) || !validVarsRevision(out.VarsRevision) || out.Skipped == nil ||
		len(out.Skipped) > maxComposeSkipped {
		return errComposeProjection
	}
	for _, s := range out.Skipped {
		if s.Line < 1 || s.Line > 64<<10 || !composeSkipped[s.Reason] {
			return errComposeProjection
		}
	}
	return nil
}
