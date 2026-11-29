package dockeredit

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type stackTestTransport func(*http.Request) (*http.Response, error)

func (fn stackTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

// TestStackLabelQueries checks the fixed read-only API routes and filters.
func TestStackLabelQueries(t *testing.T) {
	filters := []string{"com.docker.compose.project=media", "io.dockpit.stack=media"}
	ctx := t.Context()
	for _, tc := range []struct {
		path string
		all  bool
		body string
		call func(*HTTPEngine) (map[string]string, error)
	}{
		{"/containers/json", true, `[{"Labels":{"io.dockpit.stack":"media"}}]`, func(e *HTTPEngine) (map[string]string, error) {
			rows, err := e.ContainersByLabel(ctx, filters...)
			if err != nil || len(rows) != 1 {
				return nil, err
			}
			return rows[0].Labels, nil
		}},
		{"/networks", false, `[{"Labels":{"io.dockpit.stack":"media"}}]`, func(e *HTTPEngine) (map[string]string, error) {
			rows, err := e.NetworksByLabel(ctx, filters...)
			if err != nil || len(rows) != 1 {
				return nil, err
			}
			return rows[0].Labels, nil
		}},
		{"/volumes", false, `{"Volumes":[{"Labels":{"io.dockpit.stack":"media"}}],"Warnings":null}`, func(e *HTTPEngine) (map[string]string, error) {
			rows, err := e.VolumesByLabel(ctx, filters...)
			if err != nil || len(rows) != 1 {
				return nil, err
			}
			return rows[0].Labels, nil
		}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var requests int
			e := &HTTPEngine{client: &http.Client{Transport: stackTestTransport(func(r *http.Request) (*http.Response, error) {
				requests++
				if r.Method != http.MethodGet || r.URL.Path != APIPrefix+tc.path {
					t.Errorf("request = %s %s, want GET %s", r.Method, r.URL.Path, APIPrefix+tc.path)
				}
				query := r.URL.Query()
				var decoded map[string][]string
				if err := json.Unmarshal([]byte(query.Get("filters")), &decoded); err != nil {
					t.Error(err)
				}
				wantAll := ""
				if tc.all {
					wantAll = "true"
				}
				if !reflect.DeepEqual(decoded, map[string][]string{"label": filters}) || query.Get("all") != wantAll {
					t.Errorf("query = %s, want label filters %q and all = %q", query, filters, wantAll)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}}
			labels, err := tc.call(e)
			if err != nil || labels[dockpitStackLabel] != "media" {
				t.Errorf("label list = %v, %v, want media label", labels, err)
			}
			if requests != 1 {
				t.Errorf("requests = %d, want 1", requests)
			}
		})
	}
}

// TestStackVolumeListRejectsPartialResponse requires a complete collision check.
func TestStackVolumeListRejectsPartialResponse(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing volumes", `{}`},
		{"partial list", `{"Volumes":[],"Warnings":["a volume driver did not respond"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &HTTPEngine{client: &http.Client{Transport: stackTestTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}}
			if _, err := e.VolumesByLabel(t.Context(), composeProjectLabel); !errors.Is(err, ErrEngine) {
				t.Errorf("VolumesByLabel error = %v, want ErrEngine", err)
			}
		})
	}
}
