package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestNoYAMLDependency(t *testing.T) {
	output, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("list dockpitd dependencies: %v\n%s", err, output)
	}
	for pkg := range strings.FieldsSeq(string(output)) {
		if strings.HasPrefix(pkg, "go.yaml.in/yaml/") || strings.HasPrefix(pkg, "gopkg.in/yaml.") {
			t.Errorf("dockpitd depends on YAML package %s", pkg)
		}
	}
}
