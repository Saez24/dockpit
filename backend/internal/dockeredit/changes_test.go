package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"
)

// changeList builds the answer of /changes from "kind path" pairs.
func changeList(t testing.TB, entries ...any) []byte {
	t.Helper()
	list := []map[string]any{}
	for i := 0; i < len(entries); i += 2 {
		list = append(list, map[string]any{"Kind": entries[i], "Path": entries[i+1]})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// UR-T-10: the rules of §6.2.
func TestJudgeChanges(t *testing.T) {
	mounts := []string{"/data", "/srv/app/config", "/etc/localtime"}
	tests := []struct {
		name string
		raw  []byte
		want []string
	}{
		{"null", []byte("null"), nil},
		{"empty", []byte("[]"), nil},
		{"leaves only", changeList(t, 0, "/var", 0, "/var/log", 1, "/var/log/a.log"), []string{"/var/log/a.log"}},
		{"sibling between parent and child", changeList(t, 0, "/a", 1, "/a-b", 1, "/a/c"), []string{"/a-b", "/a/c"}},
		{"mount target and parents", changeList(t, 1, "/data", 1, "/srv", 1, "/srv/app", 1, "/srv/app/config", 0, "/etc", 1, "/etc/localtime"), nil},
		{"parent of a mount as leaf", changeList(t, 0, "/srv/app"), nil},
		{"below a mount counts", changeList(t, 1, "/data", 1, "/data/x"), []string{"/data/x"}},
		{"prefix of a mount name", changeList(t, 1, "/dat", 1, "/database"), []string{"/dat", "/database"}},
		{"volatile dirs", changeList(t, 1, "/run", 1, "/run/a", 0, "/var/run", 1, "/var/run/b", 1, "/tmp", 1, "/tmp/c/d", 2, "/tmp/e"), nil},
		{"like volatile", changeList(t, 1, "/tmpx", 1, "/running"), []string{"/running", "/tmpx"}},
		{"log and cache count", changeList(t, 1, "/var/log/x", 1, "/var/cache/y", 1, "/app/z.pid"), []string{"/app/z.pid", "/var/cache/y", "/var/log/x"}},
		{"deletion", changeList(t, 2, "/etc/nginx/conf.d/default.conf"), []string{"/etc/nginx/conf.d/default.conf"}},
		{"deleted mount target", changeList(t, 2, "/data", 2, "/srv/app"), []string{"/data", "/srv/app"}},
		{"listed twice", changeList(t, 1, "/a", 1, "/a"), []string{"/a"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := judgeChanges(tc.raw, mounts)
			if !got.Complete || !slices.Equal(got.Paths, tc.want) || got.Total != len(tc.want) || got.Warns() != (len(tc.want) > 0) {
				t.Errorf("judgeChanges = %+v, want %v", got, tc.want)
			}
		})
	}
}

// UR-T-10: what cannot be read warns without a count.
func TestJudgeChangesFailsClosed(t *testing.T) {
	many := make([]any, 0, 2*(maxChanges+1))
	for i := range maxChanges + 1 {
		many = append(many, 1, fmt.Sprintf("/f%d", i))
	}
	tests := map[string][]byte{
		"truncated":     []byte(`[{"Path":"/a","Kind":1},`),
		"not a list":    []byte(`{}`),
		"unknown kind":  changeList(t, 3, "/a"),
		"negative kind": changeList(t, -1, "/a"),
		"no kind":       []byte(`[{"Path":"/a"}]`),
		"no path":       []byte(`[{"Kind":1}]`),
		"relative":      changeList(t, 1, "a/b"),
		"root":          changeList(t, 0, "/"),
		"not clean":     changeList(t, 1, "/tmp/../etc/passwd"),
		"nul":           changeList(t, 1, "/a\x00b"),
		"too many":      changeList(t, many...),
		"too large":     []byte(`[{"Kind":1,"Path":"/` + strings.Repeat("a", maxChangesBody) + `"}]`),
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			got := judgeChanges(raw, nil)
			if got.Complete || got.Total != 0 || len(got.Paths) != 0 || !got.Warns() || !ValidLayerChanges(got) {
				t.Errorf("judgeChanges = %+v, want incomplete", got)
			}
		})
	}
	if got := judgeChanges(changeList(t, many[:2*maxChanges]...), nil); !got.Complete || got.Total != maxChanges || len(got.Paths) != MaxChangePaths {
		t.Errorf("at the limit: complete %v total %d paths %d", got.Complete, got.Total, len(got.Paths))
	}
}

// UR-T-10: paths are chosen by the container.
func TestChangePathsCleaned(t *testing.T) {
	got := judgeChanges(changeList(t, 1, "/a\x1b[31m\r\n\u0085\u202e\u200f\u2066\u2028b", 1, "/l/"+strings.Repeat("ä", 500)), nil)
	want := []string{"/a[31mb", "/l/" + strings.Repeat("ä", MaxChangePath-3)}
	if !slices.Equal(got.Paths, want) || !ValidLayerChanges(got) {
		t.Errorf("paths = %q, want %q", got.Paths, want)
	}
	for _, bad := range []*LayerChanges{
		nil, {Complete: true}, {Paths: []string{"/a\n"}, Total: 1, Complete: true}, {Paths: []string{"/a\u202e"}, Total: 1, Complete: true},
		{Paths: []string{"rel"}, Total: 1, Complete: true}, {Paths: []string{"/a"}, Total: 0, Complete: true},
		{Paths: []string{}, Total: 3}, {Paths: []string{"/" + strings.Repeat("a", MaxChangePath)}, Total: 1, Complete: true},
	} {
		if ValidLayerChanges(bad) {
			t.Errorf("ValidLayerChanges(%+v) = true", bad)
		}
	}
}

func TestCapAndMergeLayerChanges(t *testing.T) {
	long := "/" + strings.Repeat("a", MaxChangePath-1)
	list := make([]*LayerChanges, 64)
	for i := range list {
		list[i] = &LayerChanges{Paths: slices.Repeat([]string{long}, MaxChangePaths), Total: 60, Complete: true}
	}
	CapLayerPaths(list)
	size := 0
	for _, c := range list {
		if c.Total != 60 {
			t.Fatalf("total = %d", c.Total)
		}
		for _, p := range c.Paths {
			size += len(p)
		}
	}
	if size > maxChangePathBytes || size == 0 {
		t.Errorf("paths = %d bytes", size)
	}
	CapLayerPaths(nil)

	a := &LayerChanges{Paths: []string{"/b", "/a"}, Total: 2, Complete: true}
	if got := MergeLayerChanges([]*LayerChanges{a, {Paths: []string{"/a"}, Total: 1, Complete: true}}); got.Total != 3 ||
		!slices.Equal(got.Paths, []string{"/a", "/b"}) || !got.Complete {
		t.Errorf("merged = %+v", got)
	}
	if got := MergeLayerChanges([]*LayerChanges{a, incompleteChanges()}); got.Complete || got.Total != 0 || len(got.Paths) != 0 {
		t.Errorf("merged with incomplete = %+v", got)
	}
}

type layerFake struct {
	inspect    string
	inspectErr error
	changes    func(ctx context.Context) ([]byte, error)
}

func (f layerFake) ContainerInspect(context.Context, string, bool) ([]byte, error) {
	return []byte(f.inspect), f.inspectErr
}

func (f layerFake) ContainerChanges(ctx context.Context, _ string) ([]byte, error) {
	return f.changes(ctx)
}

// UR-T-10: mount targets come from the inspect; errors and the time limit warn.
func TestMeasureLayer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		list := func(context.Context) ([]byte, error) {
			return changeList(t, 1, "/data", 1, "/cache", 1, "/own"), nil
		}
		inspect := `{"Mounts":[{"Destination":"/data/"}],"HostConfig":{"Tmpfs":{"/cache":""}}}`
		if got := MeasureLayer(t.Context(), layerFake{inspect: inspect, changes: list}, jfID); !slices.Equal(got.Paths, []string{"/own"}) {
			t.Errorf("paths = %v", got.Paths)
		}
		for name, f := range map[string]layerFake{
			"inspect error": {inspectErr: ErrEngine, changes: list},
			"inspect junk":  {inspect: `[]`, changes: list},
			"no HostConfig": {inspect: `{}`, changes: list},
			"changes error": {inspect: inspect, changes: func(context.Context) ([]byte, error) { return nil, ErrEngine }},
		} {
			if got := MeasureLayer(t.Context(), f, jfID); got.Complete {
				t.Errorf("%s: %+v", name, got)
			}
		}
		start := time.Now()
		hang := layerFake{inspect: inspect, changes: func(ctx context.Context) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		if got := MeasureLayer(t.Context(), hang, jfID); got.Complete || time.Since(start) != changesTimeout {
			t.Errorf("after %v: %+v", time.Since(start), got)
		}
		// A late answer is not used either.
		late := layerFake{inspect: inspect, changes: func(ctx context.Context) ([]byte, error) {
			<-ctx.Done()
			return []byte("[]"), nil
		}}
		if got := MeasureLayer(t.Context(), late, jfID); got.Complete {
			t.Errorf("late: %+v", got)
		}
		if got := MeasureLayers(t.Context(), hang, slices.Repeat([]string{jfID}, 9)); len(got) != 9 || slices.ContainsFunc(got, func(c *LayerChanges) bool { return c == nil || c.Complete }) {
			t.Errorf("many = %v", got)
		}
	})
}

// UR-T-10: a measurement leaves the deadline of its context some time, so
// that running out of it warns and does not fail what follows.
func TestMeasureLayersLeaveTime(t *testing.T) {
	hang := layerFake{inspect: `{"HostConfig":{}}`, changes: func(ctx context.Context) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	for _, tc := range []struct{ budget, used time.Duration }{
		{25 * time.Second, 22 * time.Second}, {5 * time.Second, 2 * time.Second}, {2 * time.Second, 0},
	} {
		synctest.Test(t, func(t *testing.T) {
			for name, measure := range map[string]func(context.Context) []*LayerChanges{
				"several": func(ctx context.Context) []*LayerChanges {
					return MeasureLayers(ctx, hang, slices.Repeat([]string{jfID}, 3*changesWorkers))
				},
				"one": func(ctx context.Context) []*LayerChanges { return []*LayerChanges{MeasureLayer(ctx, hang, jfID)} },
			} {
				ctx, cancel := context.WithTimeout(t.Context(), tc.budget)
				start := time.Now()
				got := measure(ctx)
				want := tc.used
				if name == "one" {
					want = min(want, changesTimeout)
				}
				if ctx.Err() != nil || time.Since(start) != want {
					t.Errorf("%s of %v: after %v, context %v; want %v", name, tc.budget, time.Since(start), ctx.Err(), want)
				}
				if slices.ContainsFunc(got, func(c *LayerChanges) bool { return c.Complete }) {
					t.Errorf("%s of %v: complete", name, tc.budget)
				}
				cancel()
			}
		})
	}
}

// UR-T-10: the call, its path and the 4 MiB limit of the real engine.
func TestHTTPEngineContainerChanges(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	size := 2
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1.44/containers/"+jfID+"/changes" {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte("[" + strings.Repeat(" ", size-2) + "]"))
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	e := NewHTTPEngine(socket)
	for _, size = range []int{2, maxChangesBody} {
		if _, err := e.ContainerChanges(t.Context(), jfID); err != nil {
			t.Errorf("%d bytes: %v", size, err)
		}
	}
	size = maxChangesBody + 1
	if _, err := e.ContainerChanges(t.Context(), jfID); !errors.Is(err, ErrEngine) {
		t.Errorf("too large: %v", err)
	}
	if _, err := e.ContainerChanges(t.Context(), "web/../../images"); !errors.Is(err, ErrEngine) {
		t.Errorf("bad id: %v", err)
	}
}

func FuzzJudgeChanges(f *testing.F) {
	f.Add(`[{"Path":"/a","Kind":1}]`, "/a")
	f.Add(`[{"Path":"/a/b","Kind":2},{"Path":"/a","Kind":0}]`, "/a/b/c")
	f.Add(`null`, "")
	f.Fuzz(func(t *testing.T, raw, mount string) {
		got := judgeChanges([]byte(raw), []string{mount})
		if !ValidLayerChanges(got) {
			t.Errorf("invalid result %+v for %q", got, raw)
		}
		for _, p := range got.Paths {
			if !utf8.ValidString(p) || strings.ContainsFunc(p, hiddenRune) {
				t.Errorf("unclean path %q", p)
			}
		}
	})
}
