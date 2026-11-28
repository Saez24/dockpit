package stackspec_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/stackspec"
)

func TestUnsupportedComposeKeys(t *testing.T) {
	const valid = "services:\n  web:\n    image: nginx\n"
	groups := []struct {
		indent string
		keys   string
	}{
		{"", "include secrets configs models x-template"},
		{"    ", "build extends env_file secrets configs profiles links external_links volumes_from pid ipc uts userns_mode cgroup cgroup_parent sysctls runtime isolation oom_kill_disable oom_score_adj device_cgroup_rules gpus storage_opt annotations platform scale expose domainname mac_address blkio_config mem_swappiness label_file attach develop provider models use_api_socket post_start pre_stop pre_start credential_spec"},
	}
	for _, group := range groups {
		for _, key := range strings.Fields(group.keys) {
			t.Run(group.indent+key, func(t *testing.T) {
				stack, findings := stackspec.Parse([]byte(valid+group.indent+key+": null\n"), "demo")
				if stack != nil {
					t.Fatal("unsupported key produced a stack")
				}
				for _, finding := range findings {
					if finding.Code == "key_unsupported" && finding.Line == 4 && finding.Column == len(group.indent)+1 && finding.Path != "" {
						return
					}
				}
				t.Fatalf("missing positioned key_unsupported finding: %+v", findings)
			})
		}
	}
}

func TestFindingsDoNotExposeYAMLSecrets(t *testing.T) {
	const secret = "privateSecret123"
	const valid = "services:\n  web:\n    image: nginx\n"
	for name, input := range map[string]string{
		"mapping value": "    environment: {PW: " + secret + "}\n    privileged: true\n",
		"unknown key":   "    " + secret + ": 1\n",
		"extension key": "    x-" + secret + ": 1\n",
		"duplicate key": "    " + secret + ": 1\n    " + secret + ": 2\n",
		"tagged value":  "    " + secret + ": !!str 1\n",
		"interpolation": "    " + secret + ": {also" + secret + ": \"${A}\"}\n",
		"invalid label": "    labels: {\"" + secret + " invalid\": x}\n",
		"duplicate env": "    environment: [PW=" + secret + ", PW=" + secret + "]\n",
		"invalid port":  "    ports: [" + secret + "]\n",
	} {
		t.Run(name, func(t *testing.T) {
			stack, findings := stackspec.Parse([]byte(valid+input), "demo")
			if stack != nil || len(findings) == 0 {
				t.Fatal("expected rejection with a finding")
			}
			encoded, err := json.Marshal(findings)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), secret) {
				t.Fatal("finding exposes YAML secret")
			}
		})
	}
}

func TestComposeTranslation(t *testing.T) {
	tests := []struct {
		name  string
		yaml  string
		order []string
		specs map[string]dockeredit.EditSpec
	}{
		{
			name:  "jellyfin",
			yaml:  "services:\n  media:\n    image: jellyfin/jellyfin\n    ports: ['8096:8096']\n    volumes: [config:/config]\n    restart: unless-stopped\nvolumes:\n  config: {}\n",
			order: []string{"media"},
			specs: map[string]dockeredit.EditSpec{
				"media": {
					Image:         "jellyfin/jellyfin",
					Ports:         []dockeredit.Port{{ContainerPort: 8096, HostPort: 8096, Protocol: "tcp"}},
					Mounts:        []dockeredit.Mount{{Type: "volume", Source: "jellyfin_config", Target: "/config"}},
					RestartPolicy: dockeredit.RestartPolicy{Name: "unless-stopped"},
				},
			},
		},
		{
			name:  "nextcloud",
			yaml:  "services:\n  app:\n    image: nextcloud:apache\n    depends_on: [redis, db]\n    environment: {PHP_MEMORY_LIMIT: 512M}\n  redis:\n    image: redis:7\n  db:\n    image: postgres:17\n",
			order: []string{"db", "redis", "app"},
			specs: map[string]dockeredit.EditSpec{
				"app":   {Image: "nextcloud:apache", Env: []dockeredit.EnvVar{{Name: "PHP_MEMORY_LIMIT", Value: "512M"}}},
				"redis": {Image: "redis:7"},
				"db":    {Image: "postgres:17"},
			},
		},
		{
			name:  "home-assistant",
			yaml:  "services:\n  home:\n    image: ghcr.io/home-assistant/home-assistant:stable\n    network_mode: host\n    restart: always\n",
			order: []string{"home"},
			specs: map[string]dockeredit.EditSpec{
				"home": {Image: "ghcr.io/home-assistant/home-assistant:stable", Network: dockeredit.Network{Mode: "host"}, RestartPolicy: dockeredit.RestartPolicy{Name: "always"}},
			},
		},
		{
			name:  "vaultwarden",
			yaml:  "name: vaultwarden\nservices:\n  vault:\n    image: vaultwarden/server:latest\n    ports: ['127.0.0.1:8080:80']\n    environment: ['SIGNUPS_ALLOWED=false']\n    read_only: true\n",
			order: []string{"vault"},
			specs: map[string]dockeredit.EditSpec{
				"vault": {
					Image:          "vaultwarden/server:latest",
					Ports:          []dockeredit.Port{{ContainerPort: 80, HostIP: "127.0.0.1", HostPort: 8080, Protocol: "tcp"}},
					Env:            []dockeredit.EnvVar{{Name: "SIGNUPS_ALLOWED", Value: "false"}},
					ReadOnlyRootfs: true,
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stack, findings := stackspec.Parse([]byte(tt.yaml), tt.name)
			if stack == nil || len(findings) != 0 {
				t.Fatalf("failed to parse project: %+v", findings)
			}
			if !reflect.DeepEqual(stack.Order, tt.order) || len(stack.Services) != len(tt.specs) {
				t.Fatalf("unexpected service order: %v, want %v", stack.Order, tt.order)
			}
			for service, want := range tt.specs {
				want.Name = tt.name + "-" + service + "-1"
				want.Logging.Driver = "json-file"
				if want.RestartPolicy.Name == "" {
					want.RestartPolicy.Name = "no"
				}
				if want.Network.Mode == "" {
					want.Network = dockeredit.Network{
						Mode:     "custom",
						Networks: []dockeredit.NetworkAttachment{{Name: tt.name + "_default"}},
					}
				}
				if got := stack.Services[service].Spec; !reflect.DeepEqual(got, want) {
					t.Errorf("%s EditSpec differs\ngot  %+v\nwant %+v", service, got, want)
				}
			}
		})
	}
}

func TestProjectResourceNames(t *testing.T) {
	const base = "services: {web: {image: nginx}}\n"
	for _, resource := range []struct{ field, code string }{
		{"networks", "network_key_invalid"},
		{"volumes", "volume_key_invalid"},
	} {
		t.Run(resource.field+"/reserved-label", func(t *testing.T) {
			assertRejected(t, base+resource.field+": {n: {labels: {Com.Docker.Compose.Project: x}}}\n", "label_reserved")
		})
		for _, name := range []string{"Net", "nét", "n et", ".n", "-n", strings.Repeat("n", 33)} {
			t.Run(resource.field+"/"+name, func(t *testing.T) {
				assertRejected(t, base+resource.field+": {'"+name+"': {}}\n", resource.code)
			})
		}
		for _, name := range []string{".external", "nét", "bad name"} {
			t.Run(resource.field+"/external/"+name, func(t *testing.T) {
				assertRejected(t, base+resource.field+": {n: {external: true, name: '"+name+"'}}\n", "invalid_value")
			})
		}
	}
	stackName, key := strings.Repeat("s", 32), strings.Repeat("n", 30)+".."
	stack, findings := stackspec.Parse([]byte(base+"networks: {"+key+": {}}\nvolumes: {"+key+": {}}\n"), stackName)
	if stack == nil || len(findings) != 0 {
		t.Fatalf("valid resource keys rejected: %+v", findings)
	}
	for _, name := range []string{stack.Networks[key].Name, stack.Volumes[key].Name} {
		if name != stackName+"_"+key {
			t.Errorf("resource name = %q", name)
		}
	}
}

func TestProjectSubnetRules(t *testing.T) {
	const base = "services: {web: {image: nginx}}\nnetworks: "
	for _, tt := range []struct{ input, code string }{
		{"{n: {ipam: {config: [{subnet: 8.8.0.0/16}]}}}", "network_subnet_not_private"},
		{"{n: {enable_ipv6: true}}", "network_ipv6_requires_subnet"},
		{"{n: {ipam: {config: [{subnet: 192.168.0.1/24}]}}}", "invalid_value"},
		{"{n: {ipam: {config: [{subnet: 192.168.0.0/24, gateway: 192.168.0.255}]}}}", "invalid_value"},
		{"{n: {ipam: {config: [{subnet: 192.168.0.0/24, ip_range: 192.168.1.0/24}]}}}", "invalid_value"},
		{"{n: {ipam: {config: [{subnet: 192.168.0.0/24}]}}, m: {ipam: {config: [{subnet: 192.168.0.0/25}]}}}", "network_subnet_overlap"},
	} {
		t.Run(tt.input, func(t *testing.T) { assertRejected(t, base+tt.input, tt.code) })
	}
}

func assertRejected(t *testing.T, input, code string) {
	t.Helper()
	stack, findings := stackspec.Parse([]byte(input), "demo")
	if stack != nil {
		t.Fatal("invalid input produced a stack")
	}
	for _, finding := range findings {
		if finding.Code == code && finding.Line > 0 && finding.Column > 0 {
			return
		}
	}
	t.Fatalf("missing positioned %s finding: %+v", code, findings)
}
