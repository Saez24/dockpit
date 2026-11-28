package sysmon

import (
	"path/filepath"
	"strconv"
	"strings"
)

type temperatureSensors struct {
	cpu, board []*reader
}

type temperatures struct {
	cpu, board       float64
	hasCPU, hasBoard bool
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
}

func (s temperatureSensors) sample() temperatures {
	cpu, hasCPU := warmestTemperature(s.cpu)
	board, hasBoard := warmestTemperature(s.board)
	return temperatures{cpu: cpu, board: board, hasCPU: hasCPU, hasBoard: hasBoard}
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
	if !t.hasCPU && !t.hasBoard {
		return b
	}
	b = append(b, `,"temperatures":{`...)
	if t.hasCPU {
		b = appendF(append(b, `"cpuC":`...), t.cpu, 1)
	}
	if t.hasBoard {
		if t.hasCPU {
			b = append(b, ',')
		}
		b = appendF(append(b, `"boardC":`...), t.board, 1)
	}
	return append(b, '}')
}
