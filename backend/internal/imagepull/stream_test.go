package imagepull

import (
	"bufio"
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestParsePullLine(t *testing.T) {
	tests := []struct {
		in  string
		ok  bool
		err string
	}{
		{`{"status":"Downloading","progressDetail":{"current":1,"total":2},"id":"a1b2c3d4e5f6"}`, true, ""},
		{`{"status":"x","unknown":1}`, true, ""},
		{`{"errorDetail":{"code":1,"message":"m"},"error":"e"}`, true, "m"},
		{`{"error":"e"}`, true, "e"},
		{`{"status":`, false, ""},
		{`[]`, false, ""},
		{`{"progressDetail":{"current":-1}}`, false, ""},
	}
	for _, tc := range tests {
		l, err := ParsePullLine([]byte(tc.in))
		if (err == nil) != tc.ok {
			t.Errorf("ParsePullLine(%s) error = %v, want ok %v", tc.in, err, tc.ok)
			continue
		}
		if err != nil && !errors.Is(err, ErrBadLine) {
			t.Errorf("ParsePullLine(%s) error %v is not ErrBadLine", tc.in, err)
		}
		if l.ErrorText() != tc.err {
			t.Errorf("ParsePullLine(%s).ErrorText() = %q, want %q", tc.in, l.ErrorText(), tc.err)
		}
	}
}

// TestTrackerFixture walks the PRELIMINARY overlay2 fixture line by line.
func TestTrackerFixture(t *testing.T) {
	var tr tracker
	sc := bufio.NewScanner(bytes.NewReader(fixture(t, "pull_overlay2.jsonl")))
	var phases []string
	for sc.Scan() {
		l, err := ParsePullLine(sc.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tr.apply(l); err != nil {
			t.Fatal(err)
		}
		p, _, _ := tr.progress()
		if len(phases) == 0 || phases[len(phases)-1] != p {
			phases = append(phases, p)
		}
	}
	if got := strings.Join(phases, ","); got != "starting,downloading,extracting" {
		t.Errorf("phases = %s", got)
	}
	_, b, ls := tr.progress()
	if b != (Bytes{3001000, 3001000}) || ls != (Layers{3, 3, 1}) {
		t.Errorf("progress = %+v %+v", b, ls)
	}
}

func FuzzParsePullLine(f *testing.F) {
	for _, s := range []string{
		`{"status":"Downloading","progressDetail":{"current":1,"total":2},"id":"a1b2c3d4e5f6"}`,
		`{"status":"Already exists","id":"a1b2c3d4e5f6"}`, `{"errorDetail":{"message":"x"}}`, `{}`, `null`,
		`{"status":"Downloading","progressDetail":{"current":9223372036854775807,"total":9223372036854775807},"id":"x"}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		l, err := ParsePullLine(b)
		if err != nil {
			return
		}
		var tr tracker
		for range 2 {
			if _, err := tr.apply(l); err != nil {
				t.Fatal(err)
			}
		}
		p, by, ls := tr.progress()
		if !phases[p] || by.Total < 0 || by.Current < 0 || ls.Done > ls.Total || ls.Cached > ls.Done || len(tr.ids) > maxLayerIDs {
			t.Fatalf("progress %s %+v %+v from %q", p, by, ls, b)
		}
	})
}
