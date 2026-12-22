package compose

import (
	"context"
	"slices"

	"github.com/Saez24/dockpit/internal/registryauth"
)

// Registry logins of compose up (docs/specs/updates-registry-settings.md §4).

// authSuffix names the credential file of a job in the run directory.
const authSuffix = ".auth"

// RegistryInfo reads which registries the daemon holds insecure or mirrors.
type RegistryInfo interface {
	RegistryConfig(ctx context.Context) (registryauth.RegistryConfig, error)
}

// composeAuth returns the logins for the images of the services of m, and
// which stored ones are held back. Without a stored login for one of them the
// daemon is not asked, and nothing differs from a run without this feature. If
// the daemon cannot say which registries are insecure or mirrored, no login is
// sent.
func (s *Service) composeAuth(ctx context.Context, m *model) registryauth.ComposeAuth {
	var none registryauth.ComposeAuth
	if s.credentials == nil || s.registries == nil {
		return none
	}
	domains := imageRegistries(m)
	if len(domains) == 0 {
		return none
	}
	stored, err := s.credentials.Stored()
	if err != nil {
		return registryauth.ComposeAuth{Unreadable: true}
	}
	matched := slices.DeleteFunc(slices.Clone(domains), func(d string) bool { return !slices.Contains(stored, d) })
	if len(matched) == 0 {
		return none
	}
	ctx, cancel := context.WithTimeout(ctx, engineTimeout)
	defer cancel()
	cfg, err := s.registries.RegistryConfig(ctx)
	if err != nil {
		s.log.Warn("compose: docker info failed, no registry login is used", "error", err)
		return registryauth.Unavailable(matched)
	}
	return s.credentials.ForCompose(domains, cfg)
}

// registryLogins is what the answer of a check says about a.
func registryLogins(a registryauth.ComposeAuth) RegistryLogins {
	return RegistryLogins{Used: append([]string{}, a.Registries...),
		Skipped: append([]registryauth.SkippedLogin{}, a.Skipped...), StoreUnreadable: a.Unreadable}
}

// imageRegistries are the registry domains of the images Compose may pull for
// the model, those of image volumes included.
func imageRegistries(m *model) []string {
	var out []string
	add := func(image any) {
		if domain := registry(unescape(text(image))); domain != "" {
			out = append(out, domain)
		}
	}
	for _, service := range m.services {
		add(service["image"])
		for _, v := range list(service["volumes"]) {
			if mount := obj(v); text(mount["type"]) == "image" {
				add(mount["source"])
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// usesAPISocket reports whether any service asks for use_api_socket: with a
// value other than false in the model, or in a file, which also covers the
// services of inactive profiles (UR-8).
func usesAPISocket(m *model, keys []KeyUse) bool {
	for _, service := range m.services {
		if v := service["use_api_socket"]; v != nil && v != false {
			return true
		}
	}
	return slices.ContainsFunc(keys, func(k KeyUse) bool { return k.Key == "use_api_socket" && k.On })
}
