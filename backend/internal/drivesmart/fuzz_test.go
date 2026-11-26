package drivesmart

import (
	"encoding/json"
	"math"
	"testing"
)

// Trimmed smartctl 7.x `-j -H -A` output for a SATA disk.
const sataSample = `{
  "json_format_version": [1, 0],
  "smartctl": {"version": [7, 3], "exit_status": 0},
  "device": {"name": "/dev/sda", "type": "sat", "protocol": "ATA"},
  "model_name": "ExampleDisk 4TB",
  "serial_number": "REDACTED",
  "smart_status": {"passed": true},
  "ata_smart_attributes": {"revision": 16, "table": [
    {"id": 194, "name": "Temperature_Celsius", "value": 64, "raw": {"value": 36, "string": "36 (Min/Max 20/45)"}}
  ]},
  "temperature": {"current": 36}
}`

// Trimmed smartctl 7.x `-j -H -A` output for an NVMe namespace.
const nvmeSample = `{
  "json_format_version": [1, 0],
  "smartctl": {"version": [7, 3], "exit_status": 0},
  "device": {"name": "/dev/nvme0n1", "type": "nvme", "protocol": "NVMe"},
  "smart_status": {"passed": true, "nvme": {"value": 0}},
  "nvme_smart_health_information_log": {"critical_warning": 0, "temperature": 41, "percentage_used": 2},
  "temperature": {"current": 41}
}`

func FuzzParseReading(f *testing.F) {
	for _, seed := range []string{
		sataSample,
		nvmeSample,
		`{"smart_status":{"passed":false}}`,
		`{"temperature":{"current":-40}}`,
		`{"temperature":{"current":150}}`,
		`{"temperature":{"current":-40.0001}}`,
		`{"temperature":{"current":150.5}}`,
		`{"temperature":{"current":1e309}}`,
		`{"temperature":{"current":"36"}}`,
		`{"smart_status":{"passed":"yes"}}`,
		`{"smart_status":null,"temperature":null}`,
		`[]`,
		`null`,
		``,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		reading, ok := parseReading(data)
		if !ok {
			if reading.Passed != nil || reading.TemperatureC != nil {
				t.Fatalf("parseReading(%q) = %+v, false; want zero Reading", data, reading)
			}
			return
		}
		if reading.Passed == nil && reading.TemperatureC == nil {
			t.Fatalf("parseReading(%q) = empty Reading, true", data)
		}
		if temp := reading.TemperatureC; temp != nil {
			if math.IsNaN(*temp) || *temp < -40 || *temp > 150 {
				t.Fatalf("parseReading(%q) temperature = %v, want within [-40, 150]", data, *temp)
			}
		}
		// The result crosses the privilege boundary as JSON; it must always encode.
		if _, err := json.Marshal(reading); err != nil {
			t.Fatalf("json.Marshal(%+v) = %v", reading, err)
		}
	})
}

func TestParseReadingSamples(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		passed bool
		temp   float64
	}{
		{"sata", sataSample, true, 36},
		{"nvme", nvmeSample, true, 41},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseReading([]byte(tt.in))
			if !ok || got.Passed == nil || *got.Passed != tt.passed || got.TemperatureC == nil || *got.TemperatureC != tt.temp {
				t.Errorf("parseReading(%s) = %+v, %v; want passed=%v temp=%v", tt.name, got, ok, tt.passed, tt.temp)
			}
		})
	}
}

func TestParseReadingTemperatureBounds(t *testing.T) {
	tests := []struct {
		in   string
		keep bool
	}{
		{`{"temperature":{"current":-40}}`, true},
		{`{"temperature":{"current":150}}`, true},
		{`{"temperature":{"current":0}}`, true},
		{`{"temperature":{"current":-40.5}}`, false},
		{`{"temperature":{"current":150.1}}`, false},
		{`{"temperature":{"current":-273}}`, false},
		{`{"temperature":{"current":65535}}`, false},
	}
	for _, tt := range tests {
		got, _ := parseReading([]byte(tt.in))
		if kept := got.TemperatureC != nil; kept != tt.keep {
			t.Errorf("parseReading(%s) kept temperature = %v, want %v", tt.in, kept, tt.keep)
		}
	}
}
