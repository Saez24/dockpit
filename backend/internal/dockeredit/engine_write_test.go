package dockeredit

import (
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHTTPEngineWrites(t *testing.T) {
	var mu sync.Mutex
	var got []string
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/tag"):
			w.WriteHeader(http.StatusCreated)
		case strings.HasSuffix(r.URL.Path, "/create"):
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"Id":"`+strings.Repeat("c", 64)+`"}`)
		case strings.HasSuffix(r.URL.Path, "/update"):
			io.WriteString(w, `{}`)
		case r.URL.Path == "/v1.44/containers/json":
			io.WriteString(w, `[]`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	e, ctx := NewHTTPEngine(sock), t.Context()
	if err := e.ContainerSetRestart(ctx, jfID, DockerRestartPolicy{Name: "no"}); err != nil {
		t.Fatal(err)
	}
	if err := e.ContainerStop(ctx, jfID, 10); err != nil {
		t.Fatal(err)
	}
	if err := e.ContainerRename(ctx, jfID, "jellyfin-dockpit-bak-0123abcd"); err != nil {
		t.Fatal(err)
	}
	if id, err := e.ContainerCreate(ctx, "jellyfin", []byte(`{"Image":"x"}`)); err != nil || id != strings.Repeat("c", 64) {
		t.Fatalf("create = %q, %v", id, err)
	}
	if err := e.ContainerStart(ctx, jfID); err != nil {
		t.Fatal(err)
	}
	if err := e.ContainerRemove(ctx, jfID, false); err != nil {
		t.Fatal(err)
	}
	if err := e.ContainerRemove(ctx, jfID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ContainersByJob(ctx, "AAAAAAAAAAAAAAAAAAAAAA"); err != nil {
		t.Fatal(err)
	}
	if err := e.ImageTag(ctx, updImgNew, updRef); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"POST /v1.44/containers/" + jfID + `/update {"RestartPolicy":{"Name":"no","MaximumRetryCount":0}}`,
		"POST /v1.44/containers/" + jfID + "/stop?t=10 ",
		"POST /v1.44/containers/" + jfID + "/rename?name=jellyfin-dockpit-bak-0123abcd ",
		`POST /v1.44/containers/create?name=jellyfin {"Image":"x"}`,
		"POST /v1.44/containers/" + jfID + "/start ",
		"DELETE /v1.44/containers/" + jfID + "?force=false&v=false ",
		"DELETE /v1.44/containers/" + jfID + "?force=true&v=false ",
		"GET /v1.44/containers/json?all=true&filters=%7B%22label%22%3A%5B%22io.dockpit.edit.job%3DAAAAAAAAAAAAAAAAAAAAAA%22%5D%7D ",
		"POST /v1.44/images/" + updImgNew + "/tag?repo=docker.io%2Fjellyfin%2Fjellyfin&tag=10.10 ",
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("requests = %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("request %d = %q, want %q", i, got[i], want[i])
		}
	}

	// Invalid input never reaches Docker.
	for name, err := range map[string]error{
		"name id":       e.ContainerStart(ctx, "jellyfin"),
		"tag image ref": e.ImageTag(ctx, "nginx:latest", updRef),
		"tag untagged":  e.ImageTag(ctx, updImgNew, "docker.io/library/nginx"),
		"tag digest":    e.ImageTag(ctx, updImgNew, updPullRef),
		"tag traversal": e.ImageTag(ctx, updImgNew, "docker.io/../x:1"),
		"rename target": e.ContainerRename(ctx, jfID, "../x"),
		"create backup": func() error { _, err := e.ContainerCreate(ctx, "x-dockpit-bak-0123abcd", nil); return err }(),
		"stop timeout":  e.ContainerStop(ctx, jfID, 301),
		"restart":       e.ContainerSetRestart(ctx, jfID, DockerRestartPolicy{Name: "sometimes"}),
		"job id":        func() error { _, err := e.ContainersByJob(ctx, "x"); return err }(),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(got) != len(want) {
		t.Errorf("invalid input reached Docker: %q", got[len(want):])
	}
}
