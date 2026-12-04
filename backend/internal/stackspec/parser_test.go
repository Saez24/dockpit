package stackspec

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"go.yaml.in/yaml/v3"
)

const basic = "services:\n  web:\n    image: alpine\n"

func readStack(t *testing.T, raw string) *Stack {
	t.Helper()
	stack, findings := Parse([]byte(raw), "demo")
	if stack == nil {
		t.Fatalf("expected a stack, findings: %+v", findings)
	}
	return stack
}

func requireFinding(t *testing.T, raw, code string) Finding {
	t.Helper()
	stack, findings := Parse([]byte(raw), "demo")
	for _, f := range findings {
		if f.Code == code && stack == nil {
			return f
		}
	}
	t.Fatalf("want %s and no stack, findings: %+v", code, findings)
	return Finding{}
}

func TestYAMLHardening(t *testing.T) {
	for _, tc := range []struct{ raw, code string }{
		{strings.Repeat("a", MaxBytes+1), "yaml_too_large"},
		{"\xff", "yaml_encoding"},
		{"x\x00", "yaml_encoding"},
		{"x\r", "yaml_encoding"},
		{strings.Repeat("a", 8193), "yaml_too_large"},
		{"# comment only\n", "yaml_empty"},
		{strings.Repeat("[", 33), "yaml_too_deep"},
		{strings.Repeat("- ", 33) + "x", "yaml_too_deep"},
		{"x-cycle: &x [*x]\n" + basic, "yaml_alias"},
		{"x-scalar: &x 1\nservices: {web: {<<: *x, image: alpine}}", "yaml_merge_key"},
		{"x-tag: &x ! 1\n" + basic, "yaml_tag"},
		{"x-tag: &x # comment\n  ! 1\n" + basic, "yaml_tag"},
		{"x-tag: {&x ! key: value}\n" + basic, "yaml_tag"},
		{"a: !!binary QQ==", "yaml_tag"},
		{"a: !!str 1", "yaml_tag"},
		{"a: !reset 1", "yaml_tag"},
		{"a: !override 1", "yaml_tag"},
		{"a: !custom 1", "yaml_tag"},
		{"a: ! 1", "yaml_tag"},
		{"? [a]\n: b", "yaml_complex_key"},
		{"1: b", "yaml_complex_key"},
		{"null: b", "yaml_complex_key"},
		{"services: {}\nservices: {}", "yaml_duplicate_key"},
		{basic + "    image: debian", "yaml_duplicate_key"},
		{basic + "    environment: {A: b, 'A': c}", "yaml_duplicate_key"},
		{basic + "    labels: {'a': b, \"\\x61\": c}", "yaml_duplicate_key"},
		{basic + "---\n" + basic, "yaml_multi_document"},
		{basic + "    read_only: yes", "type_invalid"},
		{basic + "    init: 1", "type_invalid"},
		{basic + "    privileged: true", "privileged_forbidden"},
		{basic + "    cap_add: [SYS_ADMIN]", "cap_forbidden"},
		{basic + "    volumes: [/var/run/docker.sock:/socket]", "bind_denied"},
	} {
		requireFinding(t, tc.raw, tc.code)
	}
	if f := requireFinding(t, "services: {}\nservices: {}", "yaml_duplicate_key"); f.Line != 2 || f.RelatedLine != 1 {
		t.Fatalf("duplicate positions = %+v", f)
	}
	readStack(t, "---\r\n"+strings.ReplaceAll(basic, "\n", "\r\n"))
	readStack(t, basic+"    environment: {LITERAL: '! \"'}")
	stack, notices := Parse([]byte("version: 3.8\n"+basic), "demo")
	if stack == nil || len(notices) != 1 || !notices[0].Advisory() {
		t.Fatalf("version notices: %+v", notices)
	}
}

func TestYAMLInvisibleCharacters(t *testing.T) {
	for _, r := range []rune{0x89, 0x2028, 0x2029, 0x200b, 0x200f, 0x202a, 0x202e, 0x2060, 0x2064, 0x2066, 0x2069, 0xfeff} {
		for _, prefix := range []string{"", "# é\n# ", basic + "    labels: {a", basic + "    command: \"a"} {
			f := requireFinding(t, prefix+string(r), "yaml_encoding")
			line := strings.Count(prefix, "\n") + 1
			column := len([]rune(prefix[strings.LastIndexByte(prefix, '\n')+1:])) + 1
			if f.Line != line || f.Column != column {
				t.Errorf("U+%04X: position = %d:%d, want %d:%d", r, f.Line, f.Column, line, column)
			}
		}
	}
}

func TestComposeStrictForms(t *testing.T) {
	for _, tc := range []struct{ raw, code string }{
		{"environment: [KEY]", "env_passthrough_unsupported"},
		{"environment: {KEY: null}", "env_passthrough_unsupported"},
		{"environment: [A=1,A=2]", "env_duplicate"},
		{"labels: [a=1,a=2]", "label_duplicate"},
		{"labels: [traefik.enable=true,Traefik.enable=false]", "label_duplicate"},
		{"labels: [Com.Docker.test=1,com.docker.test=2]", "label_duplicate"},
		{"extra_hosts: [\"h:1.1.1.1\",\"H=2.2.2.2\"]", "extra_host_duplicate"},
		{"ports: [\"8000-8010:80\"]", "invalid_value"},
		{"ports: [{target: 80, mode: host}]", "key_unsupported"},
		{"ports: [{target: 80, name: dns}]", "key_unsupported"},
		{"volumes: [/d]", "anonymous_volume_unsupported"},
		{"volumes: [./a:/a]", "bind_relative"},
		{"volumes: [~/a:/a]", "bind_relative"},
		{"volumes: [data:/d]", "volume_unknown"},
		{"volumes: [/srv/a:/a:z]", "key_unsupported"},
		{"volumes: [{type: bind, source: /srv/a, target: /a, bind: {create_host_path: true}}]", "invalid_value"},
		{"depends_on: [other]", "depends_on_unknown"},
		{"depends_on: [web]", "depends_on_cycle"},
		{"depends_on: {web: {condition: service_completed_successfully}}", "depends_on_condition_unsupported"},
		{"depends_on: {web: {required: false}}", "invalid_value"},
		{"depends_on: {web: {restart: true}}", "invalid_value"},
		{"labels: {'${X}': y}", "interpolation_unsupported"},
		{"environment: {'$X': y}", "interpolation_unsupported"},
		{"environment: {P: '${A:-x}'}", "interpolation_unsupported"},
		{"ports: ['$PORT']", "interpolation_unsupported"},
	} {
		requireFinding(t, basic+"    "+tc.raw+"\n", tc.code)
	}
	requireFinding(t, strings.Replace(basic, "alpine", "$IMAGE", 1), "interpolation_unsupported")
	requireFinding(t, basic+"networks: {'${N}': {}}", "interpolation_unsupported")
	requireFinding(t, "name: other\n"+basic, "project_name_mismatch")
	requireFinding(t, strings.Replace(basic, "web", "Web", 1), "service_name_invalid")
	requireFinding(t, strings.Replace(basic, "web", strings.Repeat("x", 29), 1), "service_name_invalid")
	requireFinding(t, basic+"    container_name: same\n  api: {image: alpine, container_name: same}\n", "container_name_duplicate")
	for _, s := range []string{"sh -c 'x'", "a  b", " a", "a\tb", "a b;c", "a|b", "a > b", "a\u2003b"} {
		requireFinding(t, basic+"    command: "+strconv.Quote(s), "command_string_unsupported")
	}
}

func TestComposeTranslationDetails(t *testing.T) {
	s := readStack(t, basic+`    environment: {PUID: 1000, V: 1.10, X: yes, A: $$A, B: a$, C: $1}
    command: nginx -g daemon
    ports: ["8080:80", 80, "127.0.0.1:8080:80/udp", "[::1]:8081:80"]
    volumes:
      - /srv/a:/a:ro
      - data:/d
      - {type: tmpfs, target: /t, tmpfs: {mode: 1777}}
    depends_on: [base]
  base: {image: alpine}
  a: {image: alpine, depends_on: [base]}
  z: {image: alpine}
volumes: {data: {}}
`)
	spec := s.Services["web"].Spec
	env := []dockeredit.EnvVar{
		{Name: "PUID", Value: "1000"}, {Name: "V", Value: "1.10"}, {Name: "X", Value: "yes"},
		{Name: "A", Value: "$A"}, {Name: "B", Value: "a$"}, {Name: "C", Value: "$1"},
	}
	ports := []dockeredit.Port{
		{HostPort: 8080, ContainerPort: 80, Protocol: "tcp"},
		{ContainerPort: 80, Protocol: "tcp"},
		{HostIP: "127.0.0.1", HostPort: 8080, ContainerPort: 80, Protocol: "udp"},
		{HostIP: "::1", HostPort: 8081, ContainerPort: 80, Protocol: "tcp"},
	}
	mounts := []dockeredit.Mount{
		{Type: "bind", Source: "/srv/a", Target: "/a", ReadOnly: true},
		{Type: "volume", Source: "demo_data", Target: "/d"},
		{Type: "tmpfs", Target: "/t", TmpfsMode: 0o1777},
	}
	for _, check := range []struct{ got, want any }{
		{spec.Env, env}, {spec.Ports, ports}, {spec.Mounts, mounts}, {spec.Command, []string{"nginx", "-g", "daemon"}},
		{s.Order, []string{"base", "z", "a", "web"}},
		{readStack(t, basic+"    environment: [A=b=c]").Services["web"].Spec.Env, []dockeredit.EnvVar{{Name: "A", Value: "b=c"}}},
	} {
		if !reflect.DeepEqual(check.got, check.want) {
			t.Fatalf("%+v != %+v", check.got, check.want)
		}
	}
	cycle := basic + "    depends_on: [db]\n  db: {image: alpine, depends_on: [web]}\n  aaa: {image: alpine, depends_on: [db]}\n"
	if f := requireFinding(t, cycle, "depends_on_cycle"); f.Service != "db" {
		t.Fatalf("cycle position: %+v", f)
	}
}

func TestImplicitDefaultCountsTowardNetworkLimit(t *testing.T) {
	declared := "networks: {a: {}, b: {}, c: {}, d: {}, e: {}, f: {}, g: {}, h: {}}"
	requireFinding(t, basic+declared, "too_many")
	stack := readStack(t, basic+"    networks: [a]\n"+declared)
	if len(stack.Networks) != 8 {
		t.Fatalf("networks = %+v", stack.Networks)
	}
}

func TestGateAndDecoderBoundary(t *testing.T) {
	stack, findings := parse([]byte(basic), "demo", nil, func([]byte) (*yaml.Node, Finding) {
		panic("sentinel secret")
	})
	if stack != nil || !reflect.DeepEqual(findings, []Finding{{Code: "yaml_syntax", Structural: true}}) {
		t.Fatalf("panic was not converted to a generic finding: %+v", findings)
	}
	for range 2 {
		_, release, ok := NewGate(nil).Acquire(context.Background())
		if !ok {
			t.Fatal("parse slot unavailable")
		}
		defer release()
	}
	requireFinding(t, basic, "rate_limited")
}

func TestPinnedYAMLFlowDepth(t *testing.T) {
	var document yaml.Node
	raw := strings.Repeat("[\n", 10_001) + strings.Repeat("]\n", 10_001)
	err := yaml.NewDecoder(strings.NewReader(raw)).Decode(&document)
	if err == nil || !strings.Contains(err.Error(), "exceeded max depth of 10000") {
		t.Fatalf("pinned yaml depth guard changed: %v", err)
	}
}

func parserSeeds() []string {
	return []string{
		basic, basic + "    environment: {A: '${X}', '$A': $$X}",
		"x: &a [1,2]\ny: *a\nz: {<<: *a}", "x: !reset x", strings.Repeat("[", 33),
		"\ufeff" + basic, "# \u0085\n" + basic, "a\u2028: x", "a\u2029\u200b\u202e\u2064\u2069",
	}
}

// parseTimeBudget is generous on purpose: the race detector and a loaded CI
// host slow a 256 KiB parse to a few hundred milliseconds, while a parser
// that goes quadratic needs many seconds. The allocation bound below is the
// precise guard.
const parseTimeBudget = 3 * time.Second

func TestParserBudget(t *testing.T) {
	inputs := parserSeeds()
	pad := strings.Repeat("#"+strings.Repeat("a", 1022)+"\n", MaxBytes/1024)
	scalars := "data: [\n" + strings.Repeat("  ["+strings.Repeat("a,", 1024)+"],\n", 20) + "]\n"
	inputs = append(inputs, pad, scalars+pad[:len(pad)-len(scalars)])
	files, err := filepath.Glob("testdata/fuzz/FuzzParseStack/*")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		_, argument, _ := strings.Cut(strings.TrimSpace(string(content)), "\n")
		argument = strings.TrimSuffix(strings.TrimPrefix(argument, "string("), ")")
		input, err := strconv.Unquote(argument)
		if err != nil {
			t.Fatalf("read fuzz input %s: %v", file, err)
		}
		if len(input) <= MaxBytes {
			inputs = append(inputs, input)
		}
	}
	for i, input := range inputs {
		var before, after runtime.MemStats
		data := []byte(input)
		runtime.ReadMemStats(&before)
		start := time.Now()
		Parse(data, "demo")
		elapsed := time.Since(start)
		runtime.ReadMemStats(&after)
		if allocated := after.TotalAlloc - before.TotalAlloc; elapsed > parseTimeBudget || allocated > 64<<20 {
			t.Fatalf("input %d (%d bytes) exceeded parse budget: %s, %d bytes allocated", i, len(input), elapsed, allocated)
		}
	}
}

func FuzzParseStack(f *testing.F) {
	for _, input := range parserSeeds() {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > MaxBytes {
			return
		}
		raw := []byte(input)
		stack, findings := Parse(raw, "demo")
		next, again := Parse(raw, "demo")
		if !reflect.DeepEqual(stack, next) || !reflect.DeepEqual(findings, again) {
			t.Fatal("non-deterministic parse")
		}
		if stack != nil {
			for _, service := range stack.Services {
				if violations := dockeredit.ValidateStackShape(&service.Spec); len(violations) != 0 {
					t.Fatal("translated service failed shared shape validation")
				}
			}
		}
	})
}

func FuzzPortShort(f *testing.F) {
	for _, value := range []string{"80", "8080:80", "[::1]:8080:80/udp", "8000-8010:80"} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		p, ok := portShort(value)
		if ok && (p.ContainerPort < 1 || p.ContainerPort > 65535 || p.HostPort < 0 || p.HostPort > 65535 || !portProtocol(p.Protocol)) {
			t.Fatal("invalid accepted port")
		}
	})
}

func FuzzVolumeShort(f *testing.F) {
	for _, value := range []string{"/srv/a:/a:ro", "data:/d", "./a:/a", "/a"} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		m, code := volumeShort(value)
		if code == "" && (m.Source == "" || m.Type != "bind" && m.Type != "volume") {
			t.Fatal("invalid translated mount")
		}
	})
}

func FuzzInterpolationScan(f *testing.F) {
	for _, value := range []string{"$$X", "$", "$X", "$1", "${A}", "$$$A"} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if len(value) > 1024 {
			return
		}
		quoted, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var decoded string
		if err := json.Unmarshal(quoted, &decoded); err != nil {
			t.Fatal(err)
		}
		_, blocked := interpolation(decoded)
		for _, raw := range []string{
			basic + "    environment: {A: " + string(quoted) + "}",
			basic + "    environment: {" + string(quoted) + ": x}",
		} {
			_, findings := Parse([]byte(raw), "demo")
			for _, finding := range findings {
				if finding.Code == "interpolation_unsupported" && !blocked {
					t.Fatal("interpolation in literal")
				}
			}
		}
	})
}

func FuzzStackName(f *testing.F) {
	for _, name := range []string{"ok", ".bad", "a-dockpit-bak", "a-dockpit-bak-b", strings.Repeat("a", 32)} {
		f.Add(name)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if !ValidName(name) {
			return
		}
		s, findings := Parse([]byte(basic), name)
		if dockeredit.ReservedName(name + "-web-1") {
			if s != nil || len(findings) != 1 || findings[0].Code != "name_reserved" {
				t.Fatalf("generated reserved container name was accepted: %+v", findings)
			}
			return
		}
		if s == nil || len(findings) != 0 || len(s.Services["web"].Spec.Name) > 63 {
			t.Fatal("valid project name rejected")
		}
	})
}

func FuzzFindingPath(f *testing.F) {
	for _, part := range []string{"name", "traefik.enable", "\t", "PW=secret", "X/Y", "é"} {
		f.Add(part)
	}
	f.Fuzz(func(t *testing.T, key string) {
		for _, prefix := range []string{"", "services.web.values", "services.web.environment", "services.web.labels"} {
			pattern := segmentPattern
			switch prefix {
			case "services.web.environment":
				pattern = envPattern
			case "services.web.labels":
				pattern = labelPattern
			}
			for _, i := range []int{0, 1023} {
				got := mapPath(prefix, key, i)
				indexed := fmt.Sprintf("%s[#%d]", prefix, i)
				if len(got) > 256 || got != indexed && !pattern.MatchString(key) {
					t.Fatal("invalid finding path")
				}
			}
		}
	})
}
