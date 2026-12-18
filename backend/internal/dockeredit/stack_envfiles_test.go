package dockeredit

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func TestBoundStackEnvFiles(t *testing.T) {
	many := func(n, length int) []StackEnvFile {
		out := make([]StackEnvFile, n)
		for i := range out {
			out[i] = StackEnvFile{Service: "app", Name: strings.Repeat("a", length), Source: StackEnvProject}
		}
		return out
	}
	tests := []struct {
		name      string
		in        []StackEnvFile
		want      int
		truncated bool
	}{
		{"none", nil, 0, false},
		{"all", many(MaxStackEnvFiles, 8), MaxStackEnvFiles, false},
		{"too many", many(MaxStackEnvFiles+1, 8), MaxStackEnvFiles, true},
		{"names too long", many(17, 4096), 16, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, truncated := boundStackEnvFiles(tt.in)
			if got == nil || len(got) != tt.want || truncated != tt.truncated {
				t.Errorf("boundStackEnvFiles() = %d entries, %v; want %d, %v", len(got), truncated, tt.want, tt.truncated)
			}
		})
	}
}

// SF-20: the import answer lists what was read, as an array even when empty.
func TestImportStackReturnsEnvFiles(t *testing.T) {
	entry := StackEnvFile{Service: "app", Name: "app.env", Source: StackEnvUI}
	tests := []struct {
		name string
		read []StackEnvFile
		want string
	}{
		{"files", []StackEnvFile{entry}, `"envFiles":[{"service":"app","name":"app.env","source":"ui"}],"envFilesTruncated":false`},
		{"none", nil, `"envFiles":[],"envFilesTruncated":false`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newImportFixture(t)
				const input = "raw Compose with external context"
				parse := f.s.StackParse
				f.s.StackParse = func(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, bool) {
					if string(raw) == input {
						return nil, []StackFinding{{Code: "bind_relative", Path: "services.app.volumes[0]"}}, true
					}
					return parse(ctx, raw, name)
				}
				f.s.StackPrepareImported = func(context.Context, []byte, string, map[string]*Inspect, ProjectEnvReader) ([]byte, []StackEnvFile, []StackFinding) {
					return []byte(testStackYAML), slices.Clone(tt.read), nil
				}
				res, err := f.s.ImportStackAudited(t.Context(), f.user, testStackName, input, nil)
				if err != nil {
					t.Fatalf("ImportStackAudited() = %v", err)
				}
				b, err := json.Marshal(res)
				if err != nil || !strings.Contains(string(b), tt.want) {
					t.Errorf("result = %s, %v; want %s", b, err, tt.want)
				}
			})
		})
	}
}
