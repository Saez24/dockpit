package helperapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Registry spec §8: ack_required is 409 on both update routes.
func TestAckRequiredStatus(t *testing.T) {
	err := &dockeredit.Error{Code: dockeredit.ErrCodeAckRequired}
	for name, write := range map[string]func(w http.ResponseWriter, r *http.Request){
		"container": func(w http.ResponseWriter, r *http.Request) { (&Server{}).editError(w, r, err, nil) },
		"stack":     func(w http.ResponseWriter, _ *http.Request) { stackError(w, &dockeredit.AuditEvent{}, err) },
	} {
		w := httptest.NewRecorder()
		write(w, httptest.NewRequest(http.MethodPost, "/", nil))
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"error":"ack_required"`) {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
}
