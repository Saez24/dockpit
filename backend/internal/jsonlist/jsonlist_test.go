package jsonlist

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestEach(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		limit int
		stop  int // stop after this many elements (0: never)
		want  []int
		err   bool
		many  bool
	}{
		{"null", "null", 3, 0, nil, false, false},
		{"empty", " [ ] ", 3, 0, nil, false, false},
		{"values", "[1,2,3]", 3, 0, []int{1, 2, 3}, false, false},
		{"over limit", "[1,2,3,4]", 3, 0, []int{1, 2, 3}, true, true},
		{"stop early ignores rest", "[1,2,{]", 3, 2, []int{1, 2}, false, false},
		{"object", `{"a":1}`, 3, 0, nil, true, false},
		{"string", `"x"`, 3, 0, nil, true, false},
		{"bad element", `[1,"x"]`, 3, 0, []int{1}, true, false},
		{"trailing", "[1] [2]", 3, 0, []int{1}, true, false},
		{"trailing after null", "null x", 3, 0, nil, true, false},
		{"truncated", "[1,2", 3, 0, []int{1, 2}, true, false},
		{"empty input", "", 3, 0, nil, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got []int
			err := Each(strings.NewReader(tc.in), tc.limit, func(v int) bool {
				got = append(got, v)
				return tc.stop == 0 || len(got) < tc.stop
			})
			if (err != nil) != tc.err || errors.Is(err, ErrTooMany) != tc.many {
				t.Errorf("Each(%q) error = %v, want error %v (too many %v)", tc.in, err, tc.err, tc.many)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Each(%q) elements = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func FuzzEach(f *testing.F) {
	f.Add([]byte("[1,2,3]"), 2)
	f.Add([]byte("null"), 0)
	f.Fuzz(func(t *testing.T, data []byte, limit int) {
		if limit < 0 || limit > 64 {
			return
		}
		var n int
		_ = Each(strings.NewReader(string(data)), limit, func(any) bool { n++; return true })
		if n > limit {
			t.Fatalf("Each called fn %d times with limit %d", n, limit)
		}
	})
}
