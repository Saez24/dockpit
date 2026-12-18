package api

import (
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// SF-20: dockpitd forwards only relative names with a known source.
func TestCheckStackImportEnvFiles(t *testing.T) {
	valid := dockeredit.StackEnvFile{Service: "app", Name: "secrets/app.env", Source: "ui"}
	with := func(change func(*dockeredit.StackEnvFile)) []dockeredit.StackEnvFile {
		f := valid
		change(&f)
		return []dockeredit.StackEnvFile{f}
	}
	name := func(n string) []dockeredit.StackEnvFile {
		return with(func(f *dockeredit.StackEnvFile) { f.Name = n })
	}
	long := name(strings.Repeat("a", 4000))
	for range 16 {
		long = append(long, long[0])
	}
	many := make([]dockeredit.StackEnvFile, dockeredit.MaxStackEnvFiles+1)
	for i := range many {
		many[i] = valid
	}
	tests := []struct {
		label string
		files []dockeredit.StackEnvFile
		ok    bool
	}{
		{"none", nil, true},
		{"valid", []dockeredit.StackEnvFile{valid}, true},
		{"empty name", name(""), false},
		{"directory itself", name("."), false},
		{"absolute", name("/home/alice/app.env"), false},
		{"parent", name("../app.env"), false},
		{"unclean", name("a//b.env"), false},
		{"control", name("a\x1b.env"), false},
		{"format character", name("a\u202e.env"), false},
		{"service", with(func(f *dockeredit.StackEnvFile) { f.Service = "../x" }), false},
		{"source", with(func(f *dockeredit.StackEnvFile) { f.Source = "secret" }), false},
		{"names too long", long, false},
		{"too many", many, false},
	}
	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			r := &dockeredit.StackImportResult{Revision: stRev, EnvFiles: tt.files}
			err := checkStackImport(r)
			if (err == nil) != tt.ok {
				t.Fatalf("checkStackImport() error = %v, want ok %v", err, tt.ok)
			}
			if tt.ok && (r.EnvFiles == nil || r.Findings == nil) {
				t.Errorf("lists stay nil: %+v", r)
			}
		})
	}
}
