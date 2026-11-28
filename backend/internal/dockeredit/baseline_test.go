package dockeredit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// packageCodes returns the values of every string constant named Code* in
// the non-test files of this package (violation.go and the codes defined
// next to their checks), so the filter test covers codes added later too.
func packageCodes(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, e.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	var codes []string
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, sp := range g.Specs {
				vs := sp.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if !strings.HasPrefix(n.Name, "Code") || i >= len(vs.Values) {
						continue
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					v, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					codes = append(codes, v)
				}
			}
		}
	}
	slices.Sort(codes)
	return slices.Compact(codes)
}

func TestExemptRemovesOnlyAllowedFindings(t *testing.T) {
	codes := packageCodes(t)
	for _, want := range []string{CodeLabelReserved, CodeLabelPrivileged, CodePortInUse, CodeNameInUse, CodeCapForbidden, CodeBindDenied} {
		if !slices.Contains(codes, want) {
			t.Fatalf("code catalogue %v lacks %s", codes, want)
		}
	}
	const own, other = "own", "other"
	// An edit baseline that contains everything: same labels, ports, name.
	b := &baseline{
		Kind: KindEdit, ContainerID: own,
		Spec:      &EditSpec{Name: "app", CapAdd: []string{"SYS_ADMIN"}, Devices: []Device{{Path: "/dev/sda"}}},
		OldLabels: map[string]string{"io.dockpit.x": "1", "traefik.enable": "true"},
	}
	ownOnly := map[string]bool{own: true}

	var fs []finding
	var wantKept []Violation
	for _, c := range codes {
		f := finding{Violation: violation(c, "x")}
		switch c {
		case CodeLabelReserved:
			f = finding{Violation: violation(c, "labels.io.dockpit.x"), value: "1"}
		case CodeLabelPrivileged:
			f = finding{Violation: violation(c, "labels.traefik.enable"), value: "true"}
		case CodePortInUse:
			f = finding{Violation: violation(c, "ports[80/tcp]"), holders: ownOnly}
		case CodeNameInUse:
			f = finding{Violation: violation(c, "name"), holders: ownOnly}
		default:
			// Every other code is a finding with all the facts that would
			// exempt a filterable one; it must stay nonetheless.
			f.value, f.holders = "1", ownOnly
			wantKept = append(wantKept, f.Violation)
		}
		fs = append(fs, f)
	}
	// Findings of the filterable codes that must stay.
	stay := []finding{
		{Violation: violation(CodeLabelReserved, "labels.io.dockpit.x"), value: "2"},                       // changed value
		{Violation: violation(CodeLabelPrivileged, "labels.traefik.enable"), value: "true", removed: true}, // removed (L-2)
		{Violation: violation(CodeLabelPrivileged, "labels.traefik.http"), value: "true"},                  // added
		{Violation: violation(CodePortInUse, "ports[22/tcp]"), holders: ownOnly, reserved: true},           // reserved own port (C1)
		{Violation: violation(CodePortInUse, "ports[81/tcp]"), holders: map[string]bool{own: true, other: true}},
		{Violation: violation(CodePortInUse, "ports[82/tcp]")}, // host listener only
		{Violation: violation(CodeNameInUse, "name"), holders: map[string]bool{other: false}},
		{Violation: violation(CodeNameInUse, "name"), holders: map[string]bool{own: true, other: false}},
	}
	for _, f := range stay {
		fs = append(fs, f)
		wantKept = append(wantKept, f.Violation)
	}
	if got := exempt(b, fs); !slices.Equal(got, wantKept) {
		t.Errorf("exempt(edit baseline) =\n%v\nwant\n%v", got, wantKept)
	}

	// An own port with only a stopped other holder is exempt.
	if got := exempt(b, []finding{{Violation: violation(CodePortInUse, "p"), holders: map[string]bool{own: false, other: false}}}); len(got) != 0 {
		t.Errorf("own port with stopped other holder: exempt = %v, want none", got)
	}

	// The create baseline is empty: nothing is ever removed.
	if got := exempt(&baseline{Kind: KindCreate}, fs); len(got) != len(fs) {
		t.Errorf("exempt(create baseline) removed %d of %d findings", len(fs)-len(got), len(fs))
	}
}

func TestBaselineLabels(t *testing.T) {
	s := validSpec()
	s.Labels = map[string]string{"traefik.enable": "true"}
	edit := &baseline{Kind: KindEdit, ContainerID: jfID, OldLabels: map[string]string{"traefik.enable": "true"}}
	create := &baseline{Kind: KindCreate}
	fields := func() []finding { return checkFields(s, &Policy{}, hostState{NumCPU: 4}) }

	if got := exempt(edit, fields()); len(got) != 0 {
		t.Errorf("edit, unchanged label: %v, want none", got)
	}
	if got := exempt(create, fields()); !hasCode(got, CodeLabelPrivileged) {
		t.Errorf("create: %v, want %s", got, CodeLabelPrivileged)
	}
	s.Labels["traefik.enable"] = "false"
	if got := exempt(edit, fields()); !hasCode(got, CodeLabelPrivileged) {
		t.Errorf("edit, changed label: %v, want %s", got, CodeLabelPrivileged)
	}
	s.Labels = nil
	if got := exempt(edit, removedLabels(edit.OldLabels, s.Labels, &Policy{})); !hasCode(got, CodeLabelPrivileged) {
		t.Errorf("edit, removed label: %v, want %s", got, CodeLabelPrivileged)
	}
	if got := removedLabels(create.OldLabels, s.Labels, &Policy{}); len(got) != 0 {
		t.Errorf("create: removed labels %v, want none", got)
	}
}

// TestCheckSpecBaselineIndependence runs the policy inputs of the
// container-create spec (N2-N7, N15) through checkSpec with a create
// baseline and with an edit baseline whose old spec has the same value: the
// findings must be equal (§4.2, M-3).
func TestCheckSpecBaselineIndependence(t *testing.T) {
	tests := []struct {
		name string
		mod  func(sp *EditSpec)
	}{
		{"N2 cap forbidden", func(sp *EditSpec) { sp.CapAdd = []string{"SYS_ADMIN"} }},
		{"N3 cap not allowed", func(sp *EditSpec) { sp.CapAdd = []string{"NET_ADMIN"} }},
		{"N4 bind /etc", func(sp *EditSpec) {
			sp.Mounts = append(sp.Mounts, Mount{Type: "bind", Source: "/etc", Target: "/x"})
		}},
		{"N4 docker socket", func(sp *EditSpec) {
			sp.Mounts = append(sp.Mounts, Mount{Type: "bind", Source: "/var/run/docker.sock", Target: "/x"})
		}},
		{"N4 srvx", func(sp *EditSpec) {
			sp.Mounts = append(sp.Mounts, Mount{Type: "bind", Source: "/srvx/data", Target: "/x"})
		}},
		{"N5 device sda", func(sp *EditSpec) {
			sp.Devices = []Device{{Path: "/dev/sda", Permissions: "rw"}}
		}},
		{"N5 dri without release", func(sp *EditSpec) {
			sp.Devices = []Device{{Path: "/dev/dri/card0", Permissions: "rw"}}
		}},
		{"N6 host network", func(sp *EditSpec) { sp.Network = Network{Mode: "host"}; sp.Ports = nil; sp.Hostname = nil }},
		{"N7 container network", func(sp *EditSpec) { sp.Network = Network{Mode: "container:" + jfID} }},
		{"N13 reserved label", func(sp *EditSpec) { sp.Labels["io.dockpit.edit.job"] = "x" }},
		{"N14 privileged label", func(sp *EditSpec) { sp.Labels["traefik.http.routers.x.rule"] = "Host(`a`)" }},
		{"N15 port 22", func(sp *EditSpec) { sp.Ports = []Port{{80, "tcp", "", 22}} }},
		{"N15 reserved port", func(sp *EditSpec) { sp.Ports = []Port{{80, "tcp", "", 8443}} }},
		{"N15 port of running container", func(sp *EditSpec) { sp.Ports = []Port{{80, "tcp", "", 9000}} }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestService(t)
			req := previewReq(t, s, tc.mod)
			cur, err := s.load(t.Context(), "anna", jfID)
			if err != nil {
				t.Fatal(err)
			}
			old := *req.Spec // the old spec holds the same value ...
			old.Env = []EnvVar{{"OTHER", "1"}}
			edit := editBaseline(jfID, cur)
			edit.Spec = &old // ... and differs elsewhere, so there is a diff
			create := &baseline{Kind: KindCreate, DockerRootDir: edit.DockerRootDir}
			req.Spec.Name = "fresh" // a free name for both

			_, eEdit := s.checkSpec(t.Context(), "anna", edit, req.Spec)
			_, eCreate := s.checkSpec(t.Context(), "anna", create, req.Spec)
			if eEdit == nil || eCreate == nil {
				t.Fatalf("checkSpec: edit err = %v, create err = %v, want both failing", eEdit, eCreate)
			}
			if eEdit.Code != eCreate.Code || !slices.Equal(eEdit.Violations, eCreate.Violations) {
				t.Errorf("edit = %s %v, create = %s %v", eEdit.Code, eEdit.Violations, eCreate.Code, eCreate.Violations)
			}
		})
	}
}

// TestCheckSpecOwnPortAndName shows the only allowed differences: an own
// port and the own name are exempt for edit, never for create.
func TestCheckSpecOwnPortAndName(t *testing.T) {
	s, _ := newTestService(t)
	req := previewReq(t, s, func(sp *EditSpec) {
		sp.Env = []EnvVar{{"TZ", "UTC"}}
		sp.Ports = []Port{{8096, "tcp", "", 8096}}
	})
	cur, err := s.load(t.Context(), "anna", jfID)
	if err != nil {
		t.Fatal(err)
	}
	edit := editBaseline(jfID, cur)
	if _, e := s.checkSpec(t.Context(), "anna", edit, req.Spec); e != nil {
		t.Fatalf("edit with own name and port: %v", e)
	}
	create := &baseline{Kind: KindCreate, DockerRootDir: edit.DockerRootDir}
	if _, e := s.checkSpec(t.Context(), "anna", create, req.Spec); e == nil || !hasCode(e.Violations, CodeNameInUse) {
		t.Errorf("create with taken name: %v, want %s", e, CodeNameInUse)
	}
	req.Spec.Name = "fresh"
	if _, e := s.checkSpec(t.Context(), "anna", create, req.Spec); e == nil || e.Code != ErrCodePortInUse {
		t.Errorf("create with a port of a running container: %v, want %s", e, ErrCodePortInUse)
	}
}
