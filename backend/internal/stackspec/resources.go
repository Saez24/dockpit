package stackspec

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"go.yaml.in/yaml/v3"
)

var (
	sizePattern  = regexp.MustCompile(`^([0-9]{1,13})([bBkKmMgG]|[kKmMgG][bB])?$`)
	cpuPattern   = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,9})?$`)
	durationPart = regexp.MustCompile(`^([0-9]{1,6})(ms|us|h|m|s)`)
)

func parseUint(value string, maxDigits int) (int64, bool) {
	if len(value) == 0 || len(value) > maxDigits || len(value) > 1 && value[0] == '0' {
		return 0, false
	}
	return decimal(value)
}

func decimal(value string) (int64, bool) {
	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(value, 10, 64)
	return n, err == nil
}

func parseSize(value string) (int64, bool) {
	parts := sizePattern.FindStringSubmatch(value)
	if parts == nil {
		return 0, false
	}
	n, ok := parseUint(parts[1], 13)
	multiplier := int64(1)
	switch strings.ToLower(parts[2]) {
	case "k", "kb":
		multiplier = 1 << 10
	case "m", "mb":
		multiplier = 1 << 20
	case "g", "gb":
		multiplier = 1 << 30
	}
	if !ok || n > math.MaxInt64/multiplier {
		return 0, false
	}
	return n * multiplier, true
}

func parseCPUs(value string) (int64, bool) {
	if !cpuPattern.MatchString(value) {
		return 0, false
	}
	whole, fraction, _ := strings.Cut(value, ".")
	n, _ := decimal(whole)
	fraction += strings.Repeat("0", 9-len(fraction))
	ns, _ := decimal(fraction)
	return n*int64(time.Second) + ns, true
}

func parseDuration(value string, limit time.Duration) (int64, bool) {
	if value == "" {
		return 0, false
	}
	var total int64
	for count := 0; value != ""; count++ {
		parts := durationPart.FindStringSubmatch(value)
		if count == 4 || parts == nil {
			return 0, false
		}
		n, _ := decimal(parts[1])
		var unit time.Duration
		switch parts[2] {
		case "h":
			unit = time.Hour
		case "m":
			unit = time.Minute
		case "s":
			unit = time.Second
		case "ms":
			unit = time.Millisecond
		case "us":
			unit = time.Microsecond
		}
		if n > (int64(limit)-total)/int64(unit) {
			return 0, false
		}
		total += n * int64(unit)
		value = value[len(parts[0]):]
	}
	return total, true
}

func (p *parser) number(at location, parse func(string) (int64, bool)) int64 {
	if at.Kind != yaml.ScalarNode || at.ShortTag() == "!!null" || at.ShortTag() == "!!bool" {
		p.add("type_invalid", at)
		return 0
	}
	n, ok := parse(at.Value)
	if !ok {
		p.add("invalid_value", at)
		return 0
	}
	return n
}

func integer(maxDigits int) func(string) (int64, bool) {
	return func(s string) (int64, bool) { return parseUint(s, maxDigits) }
}

func swapSize(s string) (int64, bool) {
	if s == "-1" {
		return -1, true
	}
	return parseSize(s)
}

func duration(limit time.Duration) func(string) (int64, bool) {
	return func(s string) (int64, bool) { return parseDuration(s, limit) }
}

func (p *parser) resources(at location, s *dockeredit.EditSpec, positions map[string]location) {
	s.Logging.Driver = "json-file"
	r := &s.Resources
	set := func(path string, n location, dst *int64, parse func(string) (int64, bool)) {
		if _, exists := positions[path]; exists {
			p.add("value_conflict", n)
			return
		}
		positions[path] = n
		*dst = p.number(n, parse)
	}
	p.object(at, func(key string, n location) bool {
		switch key {
		case "mem_limit":
			set("resources.memoryBytes", n, &r.MemoryBytes, parseSize)
		case "mem_reservation":
			set("resources.memoryReservationBytes", n, &r.MemoryReservationBytes, parseSize)
		case "memswap_limit":
			set("resources.memorySwapBytes", n, &r.MemorySwapBytes, swapSize)
		case "cpus":
			set("resources.nanoCpus", n, &r.NanoCPUs, parseCPUs)
		case "cpu_shares":
			set("resources.cpuShares", n, &r.CPUShares, integer(6))
		case "cpuset":
			positions["resources.cpusetCpus"] = n
			r.CpusetCpus = p.text(n)
		case "pids_limit":
			set("resources.pidsLimit", n, &r.PidsLimit, integer(10))
		case "shm_size":
			set("shmSizeBytes", n, &s.ShmSizeBytes, parseSize)
		case "deploy":
			p.deploy(n, r, set)
		case "logging":
			p.logging(n, &s.Logging, positions)
		case "healthcheck":
			s.Healthcheck = p.healthcheck(n, positions)
		case "stop_grace_period":
			positions["stopTimeoutSeconds"] = n
			ns := p.number(n, duration(300*time.Second))
			seconds := int((ns + int64(time.Second) - 1) / int64(time.Second))
			s.StopTimeoutSeconds = &seconds
		}
		return true
	})
}

func (p *parser) deploy(at location, r *dockeredit.Resources, set func(string, location, *int64, func(string) (int64, bool))) {
	p.object(at, func(key string, n location) bool {
		switch key {
		case "replicas":
			if n.Kind != yaml.ScalarNode || n.Value != "1" {
				p.add("key_unsupported", n)
			}
		case "resources":
			p.object(n, func(group string, fields location) bool {
				if group != "limits" && group != "reservations" {
					return false
				}
				p.object(fields, func(field string, v location) bool {
					if group == "reservations" {
						if field != "memory" {
							return false
						}
						set("resources.memoryReservationBytes", v, &r.MemoryReservationBytes, parseSize)
						return true
					}
					switch field {
					case "cpus":
						set("resources.nanoCpus", v, &r.NanoCPUs, parseCPUs)
					case "memory":
						set("resources.memoryBytes", v, &r.MemoryBytes, parseSize)
					case "pids":
						set("resources.pidsLimit", v, &r.PidsLimit, integer(10))
					default:
						return false
					}
					return true
				})
				return true
			})
		default:
			return false
		}
		return true
	})
}

func (p *parser) logging(at location, l *dockeredit.Logging, positions map[string]location) {
	positions["logging"] = at
	p.object(at, func(key string, n location) bool {
		switch key {
		case "driver":
			positions["logging.driver"] = n
			l.Driver = p.text(n)
		case "options":
			p.object(n, func(option string, v location) bool {
				switch option {
				case "max-size":
					positions["logging.maxSize"] = v
					l.MaxSize = p.text(v)
				case "max-file":
					positions["logging.maxFile"] = v
					l.MaxFile = int(p.number(v, integer(3)))
				default:
					return false
				}
				return true
			})
		default:
			return false
		}
		return true
	})
}

func (p *parser) healthcheck(at location, positions map[string]location) *dockeredit.Healthcheck {
	positions["healthcheck"] = at
	positions["healthcheck.test"] = at
	h := new(dockeredit.Healthcheck)
	disabled := false
	p.object(at, func(key string, n location) bool {
		switch key {
		case "test":
			positions["healthcheck.test"] = n
			if n.Kind == yaml.SequenceNode {
				h.Test = p.strings(n)
			} else {
				h.Test = []string{"CMD-SHELL", p.text(n)}
			}
		case "disable":
			disabled = p.bool(n)
		case "interval":
			positions["healthcheck.intervalNs"] = n
			h.IntervalNs = p.number(n, duration(time.Hour))
		case "timeout":
			positions["healthcheck.timeoutNs"] = n
			h.TimeoutNs = p.number(n, duration(time.Hour))
		case "start_period":
			positions["healthcheck.startPeriodNs"] = n
			h.StartPeriodNs = p.number(n, duration(time.Hour))
		case "start_interval":
			positions["healthcheck.startIntervalNs"] = n
			h.StartIntervalNs = p.number(n, duration(time.Hour))
		case "retries":
			positions["healthcheck.retries"] = n
			h.Retries = int(p.number(n, integer(3)))
		default:
			return false
		}
		return true
	})
	if disabled {
		h.Test = []string{"NONE"}
	}
	return h
}
