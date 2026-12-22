// Registry credential routes (docs/specs/updates-registry-settings.md §8).
package api

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/registryauth"
)

const registryLookupTimeout = 5 * time.Second

// resolveHost returns the A and AAAA addresses of a registry name.
func resolveHost(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// registryCodes are the codes forwarded from the helper, with the statuses
// they may come with. Anything else is internal.
var registryCodes = map[string][]int{
	registryauth.CodeInvalidInput:           {http.StatusBadRequest, http.StatusUnprocessableEntity},
	registryauth.CodeRegistryInsecure:       {http.StatusUnprocessableEntity},
	registryauth.CodeRegistryAuthFailed:     {http.StatusUnprocessableEntity},
	registryauth.CodeCredentialsUnavailable: {http.StatusServiceUnavailable, http.StatusNotFound, http.StatusMethodNotAllowed},
	registryauth.CodeCredentialsFull:        {http.StatusConflict},
	registryauth.CodeNotFound:               {http.StatusNotFound},
	registryauth.CodeRateLimited:            {http.StatusTooManyRequests},
	registryauth.CodeDockerUnavailable:      {http.StatusServiceUnavailable},
	registryauth.CodeInternal:               {http.StatusInternalServerError},
	"elevation_required":                    {http.StatusForbidden},
}

// registerRegistryRoutes adds the credential routes. All need the
// Verwaltungszugriff; the list never extends it. Require checks CSRF token and
// origin of PUT and DELETE.
func (s *Server) registerRegistryRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/registries", s.registryRoute(registryauth.OpList, false, s.registryList))
	mux.Handle("PUT /api/registries/{registry}", s.registryRoute(registryauth.OpSet, true, s.registrySet))
	mux.Handle("DELETE /api/registries/{registry}", s.registryRoute(registryauth.OpDelete, true, s.registryDelete))
}

type registryHandler func(http.ResponseWriter, *http.Request, *registryauth.AuditEvent)

// registryRoute applies the elevation gate and audits: changes always, the
// list only when denied.
func (s *Server) registryRoute(op string, change bool, handle registryHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := registryauth.AuditEvent{Operation: op, User: auth.UserFrom(r.Context()), Outcome: "denied"}
		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.edit == nil {
				ev.Outcome = registryauth.CodeCredentialsUnavailable
				httpjson.Error(w, http.StatusServiceUnavailable, registryauth.CodeCredentialsUnavailable)
				return
			}
			handle(w, r, &ev)
		})
		if change {
			s.auth.RequireElevated(inner).ServeHTTP(w, r)
		} else {
			s.auth.RequireElevatedNoExtend(inner).ServeHTTP(w, r)
		}
		if change || ev.Outcome == "denied" {
			s.audit.Registry(r, ev)
		}
	})
}

// registryFailure maps a helper error to the fixed public vocabulary.
func (s *Server) registryFailure(w http.ResponseWriter, r *http.Request, ev *registryauth.AuditEvent, err error) {
	var f *helperapi.RegistryFailure
	switch {
	case errors.Is(err, helperapi.ErrEditUnavailable):
		ev.Outcome = "helper_unavailable"
		s.log.WarnContext(r.Context(), "registry helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	case !errors.As(err, &f) || !slices.Contains(registryCodes[f.Code], f.Status):
		ev.Outcome = "internal"
		s.log.ErrorContext(r.Context(), "registry helper response rejected", "err", err)
		httpjson.Error(w, http.StatusInternalServerError, httpjson.CodeInternal)
		return
	}
	ev.Outcome = f.Code
	status := f.Status
	switch f.Code {
	case "elevation_required":
		ev.Outcome = "denied"
		s.auth.RejectElevation(r.Context())
	case registryauth.CodeRateLimited:
		w.Header().Set("Retry-After", "60")
	case registryauth.CodeCredentialsUnavailable:
		status = http.StatusServiceUnavailable // also for a missing route
	}
	httpjson.Error(w, status, httpjson.Code(f.Code))
}

func (s *Server) registryList(w http.ResponseWriter, r *http.Request, ev *registryauth.AuditEvent) {
	list, err := s.edit.RegistryList(r.Context(), auth.ElevationTokenFrom(r.Context()))
	if err != nil {
		s.registryFailure(w, r, ev, err)
		return
	}
	httpjson.Write(w, http.StatusOK, list)
}

// registryName validates the path value before it reaches a resolver or a
// helper path.
func registryName(w http.ResponseWriter, r *http.Request, ev *registryauth.AuditEvent) (string, bool) {
	name := r.PathValue("registry")
	if !registryauth.ValidRegistry(name) {
		ev.Outcome = registryauth.CodeInvalidInput
		httpjson.Error(w, http.StatusUnprocessableEntity, httpjson.CodeInvalidInput)
		return "", false
	}
	ev.Registry = name
	return name, true
}

// decodeRegistryBody strictly decodes a body of at most 8 KiB. The decoder
// error is never logged: it can quote the token.
func decodeRegistryBody(w http.ResponseWriter, r *http.Request, v any, ev *registryauth.AuditEvent) bool {
	r.Body = io.NopCloser(largeBody(w, r, registryauth.MaxBody))
	err := httpjson.Decode(w, r, v, registryauth.MaxBody)
	if err == nil {
		return true
	}
	ev.Outcome = "invalid"
	if errors.Is(err, httpjson.ErrMediaType) {
		httpjson.Error(w, http.StatusUnsupportedMediaType, httpjson.CodeUnsupportedMedia)
		return false
	}
	httpjson.Error(w, http.StatusBadRequest, httpjson.CodeInvalidInput)
	return false
}

// credentialBody is what the browser sends; the addresses are never its.
type credentialBody struct {
	Username string              `json:"username"`
	Token    registryauth.Secret `json:"token"`
}

// registrySet checks the fields, resolves the registry name and forwards both
// to the helper, which has no network of its own. Nothing is kept here (UR-3).
func (s *Server) registrySet(w http.ResponseWriter, r *http.Request, ev *registryauth.AuditEvent) {
	name, ok := registryName(w, r, ev)
	if !ok {
		return
	}
	var body credentialBody
	if !decodeRegistryBody(w, r, &body, ev) {
		return
	}
	if !registryauth.ValidToken(body.Token) || !registryauth.ValidUsername(body.Username, body.Token) {
		ev.Outcome = registryauth.CodeInvalidInput
		httpjson.Error(w, http.StatusUnprocessableEntity, httpjson.CodeInvalidInput)
		return
	}
	ev.Username = body.Username
	ctx, cancel := context.WithTimeout(r.Context(), registryLookupTimeout)
	defer cancel()
	addrs, err := s.resolve(ctx, name)
	if err != nil || len(addrs) == 0 {
		ev.Outcome = registryauth.CodeRegistryUnreachable
		s.log.WarnContext(r.Context(), "registry name not resolved", "registry", name, "err", err)
		httpjson.Error(w, http.StatusUnprocessableEntity, registryauth.CodeRegistryUnreachable)
		return
	}
	req := registryauth.SetRequest{Username: body.Username, Token: body.Token, Addresses: addressStrings(addrs)}
	res, err := s.edit.RegistrySet(r.Context(), auth.ElevationTokenFrom(r.Context()), name, req)
	if err != nil {
		s.registryFailure(w, r, ev, err)
		return
	}
	ev.Outcome, ev.Result, ev.RegistryAllowed, ev.Unverified = "success", res.Result, res.RegistryAllowed, res.Unverified
	httpjson.Write(w, http.StatusOK, res)
}

// addressStrings returns at most 16 distinct addresses, without zone and with
// IPv4-in-IPv6 unpacked. Loopback, private and link-local ones come first: they
// are the ones the helper's insecure ranges cover, and must survive the cut.
func addressStrings(addrs []netip.Addr) []string {
	clean := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		clean = append(clean, a.WithZone("").Unmap())
	}
	rank := func(a netip.Addr) int {
		if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(clean, func(a, b netip.Addr) int { return rank(a) - rank(b) })
	var out []string
	for _, a := range clean {
		if v := a.String(); len(out) < registryauth.MaxAddresses && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) registryDelete(w http.ResponseWriter, r *http.Request, ev *registryauth.AuditEvent) {
	name, ok := registryName(w, r, ev)
	if !ok {
		return
	}
	var body registryauth.DeleteRequest
	if !decodeRegistryBody(w, r, &body, ev) {
		return
	}
	if body.ConfirmName != name {
		ev.Outcome = registryauth.CodeInvalidInput
		httpjson.Error(w, http.StatusUnprocessableEntity, httpjson.CodeInvalidInput)
		return
	}
	if err := s.edit.RegistryDelete(r.Context(), auth.ElevationTokenFrom(r.Context()), name, body.ConfirmName); err != nil {
		s.registryFailure(w, r, ev, err)
		return
	}
	ev.Outcome = "success"
	httpjson.Write(w, http.StatusOK, struct{}{})
}
