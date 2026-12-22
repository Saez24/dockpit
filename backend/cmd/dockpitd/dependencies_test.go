package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestNoYAMLDependency keeps dockpitd free of YAML: neither a YAML module
// nor the helper's stack parser or the YAML run of the config worker may be
// linked in (stack spec §15, stack-compose SC-1).
func TestNoYAMLDependency(t *testing.T) {
	output, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("list dockpitd dependencies: %v\n%s", err, output)
	}
	for pkg := range strings.FieldsSeq(string(output)) {
		if strings.HasPrefix(pkg, "go.yaml.in/yaml/") || strings.HasPrefix(pkg, "gopkg.in/yaml.") ||
			strings.HasSuffix(pkg, "/internal/stackspec") || strings.HasSuffix(pkg, "/internal/composescan") {
			t.Errorf("dockpitd depends on YAML package %s", pkg)
		}
	}
}

// TestYAMLImporters keeps the YAML module to the two packages of the helper
// that need it: the old stack parser and the YAML run of the config worker.
func TestYAMLImporters(t *testing.T) {
	output, err := exec.Command("go", "list", "-f", `{{.ImportPath}} {{join .Imports " "}}`, "../../...").CombinedOutput()
	if err != nil {
		t.Fatalf("list packages: %v\n%s", err, output)
	}
	for line := range strings.Lines(string(output)) {
		fields := strings.Fields(line)
		for _, imported := range fields[1:] {
			if strings.HasPrefix(imported, "go.yaml.in/yaml/") && !strings.HasSuffix(fields[0], "/internal/stackspec") &&
				!strings.HasSuffix(fields[0], "/internal/composescan") {
				t.Errorf("%s imports %s", fields[0], imported)
			}
		}
	}
}
