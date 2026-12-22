package compose

// Registration is what the update check needs to know the containers of a
// registered project (spec §8, §15).
type Registration struct {
	// Dir and Confirmed tell the own containers from foreign ones (SC-19).
	Dir       string
	Confirmed []string
	// Images is the image reference per service of the deployed state, for
	// containers that run a pinned ID.
	Images map[string]string
}

// Registrations returns the registered projects by name. A project whose state
// cannot be read is left out, one without a deployed state has no images.
func (s *Service) Registrations() map[string]Registration {
	names, err := s.store.names()
	if err != nil {
		s.log.Warn("compose registrations", "error", err)
		return nil
	}
	out := map[string]Registration{}
	for _, name := range names {
		p, _, err := s.store.load(name)
		if err != nil {
			continue
		}
		r := Registration{Dir: p.Dir, Confirmed: p.takeoverIDs(), Images: map[string]string{}}
		if prev, err := s.previous(p); err == nil {
			if m, err := decodeModel(prev.model); err == nil {
				for service, e := range m.services {
					r.Images[service] = unescape(text(e["image"]))
				}
			}
		}
		out[name] = r
	}
	return out
}
