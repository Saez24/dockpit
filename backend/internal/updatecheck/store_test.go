package updatecheck

import (
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
)

// UR-T-8: the store is read from /info; an unclear answer is an error.
func TestContainerdStore(t *testing.T) {
	tests := []struct {
		name, body string
		status     int
		want, fail bool
	}{
		{name: "containerd", status: 200, body: `{"Driver":"overlayfs","DriverStatus":[["driver-type","io.containerd.snapshotter.v1"]]}`, want: true},
		{name: "classic", status: 200, body: `{"Driver":"overlay2","DriverStatus":[["Backing Filesystem","extfs"]]}`},
		{name: "classic without status", status: 200, body: `{"Driver":"vfs","DriverStatus":null}`},
		{name: "no driver", status: 200, body: `{}`, fail: true},
		{name: "not json", status: 200, body: `x`, fail: true},
		{name: "error", status: 500, body: `{}`, fail: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sock := filepath.Join(t.TempDir(), "d.sock")
			ln, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1.44/info" {
					t.Errorf("call %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})}
			go srv.Serve(ln) // ends with Close
			t.Cleanup(func() { srv.Close() })
			got, err := NewHTTPEngine(sock).ContainerdStore(t.Context())
			if got != tt.want || (err != nil) != tt.fail {
				t.Errorf("ContainerdStore() = %t, %v", got, err)
			}
		})
	}
}
