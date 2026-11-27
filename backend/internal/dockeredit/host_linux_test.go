//go:build linux

package dockeredit

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"testing/synctest"
	"time"
)

// miResult is one scripted readMI answer.
type miResult struct {
	es  []MountEntry
	err error
}

func TestCheckC2(t *testing.T) {
	nsA := []MountEntry{rootEntry(20, 1, 8, 1, "/", "/"), rootEntry(21, 20, 0, 22, "/", "/proc")}
	nsA2 := []MountEntry{rootEntry(20, 1, 8, 1, "/", "/"), rootEntry(22, 20, 0, 40, "/", "/tmp")}
	nsB := []MountEntry{rootEntry(500, 499, 8, 1, "/", "/"), rootEntry(501, 500, 0, 22, "/", "/proc")}
	noRoot := []MountEntry{rootEntry(21, 20, 0, 22, "/", "/proc")}
	readErr := fmt.Errorf("%w: open /proc/100/mountinfo: boom", ErrEditUnsupported)
	const (
		d100 = "/proc/100/mountinfo"
		d200 = "/proc/200/mountinfo"
		p1   = "/proc/1/mountinfo"
	)

	tests := []struct {
		name        string
		pids        []int
		pidErr      error
		reads       []miResult
		pause       time.Duration // 0 means: no pause (-1 in the host)
		cancelAfter int           // cancel ctx after this many reads, 0: never
		want        []MountEntry
		wantErr     error
		wantPaths   []string
		wantResolve int
	}{
		{
			name: "g equal on first attempt", pids: []int{100},
			reads: []miResult{{es: nsA}, {es: nsA}}, want: nsA,
			wantPaths: []string{d100, p1}, wantResolve: 1,
		},
		{
			name: "h unequal then equal", pids: []int{100, 100},
			reads: []miResult{{es: nsB}, {es: nsA}, {es: nsA2}, {es: nsA}}, want: nsA2,
			wantPaths: []string{d100, p1, d100, p1}, wantResolve: 2,
		},
		{
			name: "i unequal twice", pids: []int{100, 100, 100},
			reads:   []miResult{{es: nsB}, {es: nsA}, {es: nsB}, {es: nsA}, {es: nsA}, {es: nsA}},
			wantErr: ErrEditUnsupported, wantPaths: []string{d100, p1, d100, p1}, wantResolve: 2,
		},
		{
			name: "j other mounts differ, root equal (N1)", pids: []int{100},
			reads: []miResult{{es: nsA2}, {es: nsA}}, want: nsA2,
			wantPaths: []string{d100, p1}, wantResolve: 1,
		},
		{
			name: "k dockerd read error", pids: []int{100, 100},
			reads:   []miResult{{err: readErr}, {es: nsA}, {es: nsA}},
			wantErr: ErrEditUnsupported, wantPaths: []string{d100}, wantResolve: 1,
		},
		{
			name: "k pid 1 read error", pids: []int{100, 100},
			reads:   []miResult{{es: nsA}, {err: readErr}, {es: nsA}, {es: nsA}},
			wantErr: ErrEditUnsupported, wantPaths: []string{d100, p1}, wantResolve: 1,
		},
		{
			name: "k pid error", pidErr: errors.New("peer process is not dockerd"),
			wantErr: ErrEditUnsupported, wantResolve: 1,
		},
		{
			name: "l no root in dockerd", pids: []int{100, 100},
			reads:   []miResult{{es: noRoot}, {es: nsA}, {es: nsA}, {es: nsA}},
			wantErr: ErrEditUnsupported, wantPaths: []string{d100, p1}, wantResolve: 1,
		},
		{
			name: "l ambiguous root in pid 1", pids: []int{100, 100},
			reads:   []miResult{{es: nsA}, {es: append(append([]MountEntry{}, nsA...), nsB...)}, {es: nsA}, {es: nsA}},
			wantErr: ErrEditUnsupported, wantPaths: []string{d100, p1}, wantResolve: 1,
		},
		{
			name: "ctx cancelled during pause", pids: []int{100, 100},
			reads: []miResult{{es: nsB}, {es: nsA}, {es: nsA}, {es: nsA}},
			pause: time.Hour, cancelAfter: 2,
			wantErr: context.Canceled, wantPaths: []string{d100, p1}, wantResolve: 1,
		},
		{
			name: "m pid changes between attempts", pids: []int{100, 200},
			reads: []miResult{{es: nsB}, {es: nsA}, {es: nsA2}, {es: nsA}}, want: nsA2,
			wantPaths: []string{d100, p1, d200, p1}, wantResolve: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var resolves int
			var paths []string
			h := &LinuxHost{
				resolvePID: func(context.Context) (int, error) {
					resolves++
					if tt.pidErr != nil {
						return 0, tt.pidErr
					}
					if resolves > len(tt.pids) {
						return 0, errors.New("unexpected resolvePID call")
					}
					return tt.pids[resolves-1], nil
				},
				readMI: func(p string) ([]MountEntry, error) {
					paths = append(paths, p)
					if tt.cancelAfter > 0 && len(paths) == tt.cancelAfter {
						cancel()
					}
					if len(paths) > len(tt.reads) {
						return nil, errors.New("unexpected readMI call")
					}
					r := tt.reads[len(paths)-1]
					return r.es, r.err
				},
				retryPause: tt.pause,
			}
			if h.retryPause == 0 {
				h.retryPause = -1
			}
			got, err := h.checkC2(ctx)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Errorf("checkC2() error = %v, want %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("checkC2() = %+v, want %+v", got, tt.want)
			}
			if !reflect.DeepEqual(paths, tt.wantPaths) {
				t.Errorf("checkC2() read %q, want %q", paths, tt.wantPaths)
			}
			if resolves != tt.wantResolve {
				t.Errorf("checkC2() resolved PID %d times, want %d", resolves, tt.wantResolve)
			}
		})
	}
}

func TestCheckC2DefaultPause(t *testing.T) {
	// A zero retryPause must select the production pause, not disable it.
	synctest.Test(t, func(t *testing.T) {
		nsA := []MountEntry{rootEntry(20, 1, 8, 1, "/", "/")}
		nsB := []MountEntry{rootEntry(500, 1, 8, 1, "/", "/")}
		reads := [][]MountEntry{nsB, nsA, nsA, nsA}
		n := 0
		h := &LinuxHost{
			resolvePID: func(context.Context) (int, error) { return 100, nil },
			readMI: func(string) ([]MountEntry, error) {
				n++
				return reads[n-1], nil
			},
		}
		start := time.Now()
		if _, err := h.checkC2(t.Context()); err != nil {
			t.Fatalf("checkC2() error = %v", err)
		}
		if got := time.Since(start); got != c2RetryPause {
			t.Errorf("checkC2() paused %v, want %v", got, c2RetryPause)
		}
	})
}
