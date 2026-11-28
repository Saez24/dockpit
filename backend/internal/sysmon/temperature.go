package sysmon

import (
	"path/filepath"
	"strconv"
	"strings"
)

type temperatureSensors struct {
	cpu, board, acpi []*reader
}

type temperatures struct {
	cpu, board, acpi          float64
	hasCPU, hasBoard, hasACPI bool
}

func findTemperatureSensors(sys string) temperatureSensors {
	devices, _ := filepath.Glob(filepath.Join(sys, "class/hwmon/hwmon*"))
	var sensors temperatureSensors
	for _, device := range devices {
		driver := readFirstLine(filepath.Join(device, "name"))
		inputs, _ := filepath.Glob(filepath.Join(device, "temp[0-9]*_input"))
		for _, input := range inputs {
			label := strings.ToLower(readFirstLine(strings.TrimSuffix(input, "_input") + "_label"))
			switch {
			// k10temp before Zen (families 10h–16h) exposes a single temp1
			// without a label; Zen and later always label their sensors.
			case driver == "coretemp" && strings.HasPrefix(label, "package id "),
				driver == "k10temp" && (label == "tdie" || label == "tctl" || label == ""),
				driver == "zenpower" && label == "tdie",
				driver == "acpitz" && label == "cpu":
				sensors.cpu = append(sensors.cpu, newReader(input, 32))
			case label == "system" || label == "motherboard" || label == "mainboard" || label == "board":
				sensors.board = append(sensors.board, newReader(input, 32))
			// An unlabeled ACPI thermal zone is firmware-defined and often tracks
			// the CPU; it is reported separately, never as the board sensor.
			case driver == "acpitz" && label == "":
				sensors.acpi = append(sensors.acpi, newReader(input, 32))
			}
		}
	}
	return sensors
}

func (s temperatureSensors) close() {
	for _, sensor := range s.cpu {
		sensor.close()
	}
	for _, sensor := range s.board {
		sensor.close()
	}
	for _, sensor := range s.acpi {
		sensor.close()
	}
}

func (s temperatureSensors) sample() temperatures {
	cpu, hasCPU := warmestTemperature(s.cpu)
	board, hasBoard := warmestTemperature(s.board)
	acpi, hasACPI := warmestTemperature(s.acpi)
	return temperatures{cpu: cpu, board: board, acpi: acpi, hasCPU: hasCPU, hasBoard: hasBoard, hasACPI: hasACPI}
}

func warmestTemperature(sensors []*reader) (float64, bool) {
	var hottest int
	found := false
	for _, sensor := range sensors {
		raw, err := sensor.read()
		if err != nil {
			continue
		}
		value, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err == nil && value >= -273150 && value <= 250000 && (!found || value > hottest) {
			hottest, found = value, true
		}
	}
	return float64(hottest) / 1000, found
}

func (t temperatures) appendJSON(b []byte) []byte {
	if !t.hasCPU && !t.hasBoard && !t.hasACPI {
		return b
	}
	b = append(b, `,"temperatures":{`...)
	sep := false
	field := func(name string, v float64) {
		if sep {
			b = append(b, ',')
		}
		b, sep = appendF(append(b, name...), v, 1), true
	}
	if t.hasCPU {
		field(`"cpuC":`, t.cpu)
	}
	if t.hasBoard {
		field(`"boardC":`, t.board)
	}
	if t.hasACPI {
		field(`"acpiC":`, t.acpi)
	}
	return append(b, '}')
}
