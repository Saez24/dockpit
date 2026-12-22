package updatecheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// The settings of the web UI (registry spec §5.1, §8).
const (
	settingsFile    = "settings.json"
	settingsVersion = 1
	maxSettingsSize = 1 << 10
)

// Bounds of the check interval in hours.
const (
	MinIntervalHours = 6
	MaxIntervalHours = 168
)

// Sources of the effective interval.
const (
	SourceUI      = "ui"
	SourcePolicy  = "policy"
	SourceDefault = "default"
)

// Sources of an effective registry.
const (
	RegistryFromPolicy     = "policy"
	RegistryFromCredential = "credential"
)

// MaxSettingsBody bounds the body of settings.update.set.
const MaxSettingsBody = 1 << 10

// maxSettingsRegistries bounds the registries of an answer: policy and
// credentials hold at most 16 each.
const maxSettingsRegistries = 32

// IntervalRequest is the body of settings.update.set.
type IntervalRequest struct {
	IntervalHours int `json:"intervalHours"`
}

// Valid reports whether the interval is in range.
func (r IntervalRequest) Valid() bool { return validInterval(r.IntervalHours) }

func validInterval(h int) bool { return h >= MinIntervalHours && h <= MaxIntervalHours }

// SettingsRegistry is one registry the check may ask.
type SettingsRegistry struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// Settings is the response of settings.get.
type Settings struct {
	UpdateIntervalHours int                `json:"updateIntervalHours"`
	Source              string             `json:"source"`
	Registries          []SettingsRegistry `json:"registries"`
	Enabled             bool               `json:"enabled"`
	Reason              string             `json:"reason"`
	LastRunAt           time.Time          `json:"lastRunAt,omitzero"`
	NextRunAt           time.Time          `json:"nextRunAt,omitzero"`
}

// Valid reports whether v lies within the schema of settings.get.
func (v *Settings) Valid() bool {
	if !validInterval(v.UpdateIntervalHours) || !validReason(v.Reason) || v.Enabled != (v.Reason == "") ||
		len(v.Registries) > maxSettingsRegistries {
		return false
	}
	switch v.Source {
	case SourceUI, SourcePolicy, SourceDefault:
	default:
		return false
	}
	return !slices.ContainsFunc(v.Registries, func(r SettingsRegistry) bool {
		return !registryauth.ValidRegistry(r.Name) || r.Source != RegistryFromPolicy && r.Source != RegistryFromCredential
	})
}

type settingsData struct {
	Version             int `json:"version"`
	UpdateIntervalHours int `json:"updateIntervalHours"`
}

// loadInterval takes over a stored interval; an invalid file is ignored.
func (s *Service) loadInterval() {
	data, err := s.files.Read(settingsFile, maxSettingsSize)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	hours := 0
	if err == nil {
		hours, err = parseSettings(data)
	}
	if err != nil {
		s.log.Warn("settings ignored", "error", err)
		return
	}
	s.interval, s.source = time.Duration(hours)*time.Hour, SourceUI
}

// parseSettings decodes the settings file strictly and returns the interval.
func parseSettings(data []byte) (int, error) {
	var v settingsData
	if err := dockeredit.DecodeStrict(bytes.NewReader(data), maxSettingsSize, &v); err != nil {
		return 0, fmt.Errorf("decode settings: %w", err)
	}
	if v.Version != settingsVersion || !validInterval(v.UpdateIntervalHours) {
		return 0, errors.New("settings version or interval out of range")
	}
	return v.UpdateIntervalHours, nil
}

// Settings returns the effective settings (settings.get).
func (s *Service) Settings() *Settings {
	reason := s.reason()
	out := &Settings{Registries: []SettingsRegistry{}, Enabled: reason == "", Reason: reason}
	var fromPolicy []string
	if s.policy != nil {
		fromPolicy = *s.policy
	}
	for _, name := range s.registries() {
		source := RegistryFromCredential
		if slices.Contains(fromPolicy, name) {
			source = RegistryFromPolicy
		}
		out.Registries = append(out.Registries, SettingsRegistry{Name: name, Source: source})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out.UpdateIntervalHours, out.Source = int(s.interval/time.Hour), s.source
	out.LastRunAt = s.lastRun.UTC()
	if reason == "" {
		out.NextRunAt = s.nextRun.UTC()
	}
	return out
}

// SetInterval stores the check interval and sets the timer anew
// (settings.update.set). Every outcome is audited with the old and new value.
func (s *Service) SetInterval(user string, hours int) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.mu.Lock()
	ev := AuditEvent{Operation: OpSettingsUpdate, User: user, Outcome: "success",
		OldHours: int(s.interval / time.Hour), NewHours: hours}
	s.mu.Unlock()
	err := s.setInterval(hours)
	var e *Error
	switch {
	case errors.As(err, &e):
		ev.Outcome = e.Code
	case err != nil:
		ev.Outcome = "failed"
		s.log.Warn("settings not written", "error", err)
	}
	s.audit(ev)
	return err
}

func (s *Service) setInterval(hours int) error {
	if !validInterval(hours) {
		return invalid(nil)
	}
	if s.files == nil {
		return &Error{Status: http.StatusUnprocessableEntity, Code: CodeCheckDisabled}
	}
	data, err := json.Marshal(settingsData{Version: settingsVersion, UpdateIntervalHours: hours})
	if err == nil {
		err = s.files.Write(settingsFile, data)
	}
	if err != nil {
		return fmt.Errorf("write settings: %w", err)
	}
	s.mu.Lock()
	s.interval, s.source = time.Duration(hours)*time.Hour, SourceUI
	s.mu.Unlock()
	select {
	case s.reschedule <- struct{}{}:
	default: // one signal is pending already; the runner reads the newest value
	}
	return nil
}
