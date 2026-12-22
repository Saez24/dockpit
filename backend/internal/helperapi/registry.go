// Registry credential operations (docs/specs/updates-registry-settings.md §8).
package helperapi

import (
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// registryErrorBody is the error response of the registry routes.
type registryErrorBody struct {
	Error string `json:"error"`
}

func (s *Server) registerRegistryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/registries", s.handleRegistryList)
	mux.HandleFunc("PUT /v1/registries/{registry}", s.handleRegistrySet)
	mux.HandleFunc("DELETE /v1/registries/{registry}", s.handleRegistryDelete)
}

// registryElevated checks the grant: peek for the list, use for changes. A
// failed check is audited as denied and answered with 403.
func (s *Server) registryElevated(w http.ResponseWriter, r *http.Request, op string, extend bool) (string, bool) {
	token, now := bearer(r), time.Now()
	user := ""
	if extend {
		user = s.elevations.use(token, now)
	} else {
		user = s.elevations.peek(token, now)
	}
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		s.registryAudit(registryauth.AuditEvent{Operation: op, Outcome: "denied"})
		http.Error(w, "elevation required", http.StatusForbidden)
		return "", false
	}
	return user, true
}

func (s *Server) registryAudit(ev registryauth.AuditEvent) {
	if s.Registry.Audit != nil {
		s.Registry.Audit(ev)
	}
}

// handleRegistryList serves GET /v1/registries.
func (s *Server) handleRegistryList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.registryElevated(w, r, registryauth.OpList, false); !ok {
		return
	}
	list, err := s.Registry.List(r.Context())
	if err != nil {
		registryError(w, err)
		return
	}
	writeEdit(w, http.StatusOK, list)
}

// decodeRegistry strictly decodes the body; the decoder error is never logged,
// it can quote a token.
func (s *Server) decodeRegistry(w http.ResponseWriter, r *http.Request, v any, op, user string) bool {
	err := httpjson.Decode(w, r, v, registryauth.MaxBody)
	if err == nil {
		return true
	}
	s.registryAudit(registryauth.AuditEvent{Operation: op, Outcome: "invalid", User: user})
	if errors.Is(err, httpjson.ErrMediaType) {
		http.Error(w, "content type", http.StatusUnsupportedMediaType)
		return false
	}
	writeEdit(w, http.StatusBadRequest, registryErrorBody{Error: registryauth.CodeInvalidInput})
	return false
}

// handleRegistrySet serves PUT /v1/registries/{registry}.
func (s *Server) handleRegistrySet(w http.ResponseWriter, r *http.Request) {
	user, ok := s.registryElevated(w, r, registryauth.OpSet, true)
	if !ok {
		return
	}
	var req registryauth.SetRequest
	if !s.decodeRegistry(w, r, &req, registryauth.OpSet, user) {
		return
	}
	res, err := s.Registry.Set(r.Context(), user, r.PathValue("registry"), req)
	if err != nil {
		registryError(w, err)
		return
	}
	writeEdit(w, http.StatusOK, res)
}

// handleRegistryDelete serves DELETE /v1/registries/{registry}.
func (s *Server) handleRegistryDelete(w http.ResponseWriter, r *http.Request) {
	user, ok := s.registryElevated(w, r, registryauth.OpDelete, true)
	if !ok {
		return
	}
	var req registryauth.DeleteRequest
	if !s.decodeRegistry(w, r, &req, registryauth.OpDelete, user) {
		return
	}
	if err := s.Registry.Delete(r.Context(), user, r.PathValue("registry"), req.ConfirmName); err != nil {
		registryError(w, err)
		return
	}
	writeEdit(w, http.StatusOK, struct{}{})
}

// registryError writes a classified error.
func registryError(w http.ResponseWriter, err error) {
	var e *registryauth.Error
	if !errors.As(err, &e) {
		log.Print("registry credentials: unclassified error")
		writeEdit(w, http.StatusInternalServerError, registryErrorBody{Error: registryauth.CodeInternal})
		return
	}
	if e.Status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "60")
	}
	writeEdit(w, e.Status, registryErrorBody{Error: e.Code})
}
