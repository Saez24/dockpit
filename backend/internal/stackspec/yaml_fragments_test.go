package stackspec

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestComposeFragments(t *testing.T) {
	withFragments := `
x-first: &first
  NO_PROXY: localhost
  TOKEN: "$$HOME"
  SHARED: first
x-second: &second
  SHARED: second
  PORT: 8080
x-default: &default
  image: alpine
  environment:
    <<: [*first, *second]
    NO_PROXY: "127.0.0.1"
x-command: &command ["echo", "$$HOME"]
services:
  web:
    <<: *default
    command: *command
  worker:
    <<: *default
    image: busybox
    command: *command
`
	explicit := `
services:
  web:
    image: alpine
    environment: {NO_PROXY: "127.0.0.1", TOKEN: "$$HOME", SHARED: first, PORT: 8080}
    command: ["echo", "$$HOME"]
  worker:
    image: busybox
    environment: {NO_PROXY: "127.0.0.1", TOKEN: "$$HOME", SHARED: first, PORT: 8080}
    command: ["echo", "$$HOME"]
`
	got, want := readStack(t, withFragments), readStack(t, explicit)
	for name, svc := range want.Services {
		if actual := got.Services[name]; !reflect.DeepEqual(actual.Spec, svc.Spec) {
			t.Errorf("service %s config differs from explicit configuration", name)
		}
	}
}

func TestQuotedMergeKeyIsLiteral(t *testing.T) {
	readStack(t, "x-fragment: {'<<': plain}\n"+basic)
	requireFinding(t, basic+"    '<<': plain\n", "key_unsupported")
}

func TestFragmentSafety(t *testing.T) {
	tests := []struct{ name, raw, code string }{
		{"merged denied field", "x-denied: &shared {privileged: true}\nservices: {web: {<<: *shared, image: alpine}}", "privileged_forbidden"},
		{"duplicate in fragment", "x-default: &shared {image: alpine, image: busybox}\n" + basic, "yaml_duplicate_key"},
		{"duplicate merges", "x-default: &shared {image: alpine}\nservices: {web: {<<: *shared, <<: *shared}}", "yaml_duplicate_key"},
		{"unknown interpolation", "x-default: &shared {command: \"$HOME\"}\n" + basic, "interpolation_unsupported"},
		{"invalid sequence merge", "x-list: &list [value]\nservices: {web: {<<: *list, image: alpine}}", "yaml_merge_key"},
		{"recursive merge", "x-map: &map {<<: *map}\n" + basic, "yaml_alias"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requireFinding(t, test.raw, test.code)
		})
	}
}

func TestFragmentExpansionLimits(t *testing.T) {
	t.Run("depth", func(t *testing.T) {
		var raw strings.Builder
		basicAnchor := "x-0: &a0 value\n"
		raw.WriteString(basicAnchor)
		for i := 1; i <= maxDepth; i++ {
			fmt.Fprintf(&raw, "x-%d: &a%d [*a%d]\n", i, i, i-1)
		}
		raw.WriteString(basic)
		requireFinding(t, raw.String(), "yaml_too_deep")
	})
	t.Run("nodes", func(t *testing.T) {
		var raw strings.Builder
		raw.WriteString("x-0: &a0 v\n")
		for i := 1; i < 7; i++ {
			fmt.Fprintf(&raw, "x-%d: &a%d [%s*a%d]\n", i, i, strings.Repeat(fmt.Sprintf("*a%d,", i-1), 9), i-1)
		}
		raw.WriteString(basic)
		requireFinding(t, raw.String(), "yaml_too_many_nodes")
	})
	t.Run("bytes", func(t *testing.T) {
		raw := "x-0: &a0 " + strings.Repeat("x", 4000) + "\nx-1: [" + strings.Repeat("*a0,", 70) + "*a0]\n" + basic
		requireFinding(t, raw, "yaml_too_large")
	})
}
