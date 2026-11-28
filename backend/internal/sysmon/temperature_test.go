package sysmon

import "testing"

func TestHardwareTemperatures(t *testing.T) {
	sys := t.TempDir()
	w(sys, "class/hwmon/hwmon0/name", "coretemp\n")
	w(sys, "class/hwmon/hwmon0/temp1_label", "Package id 0\n")
	w(sys, "class/hwmon/hwmon0/temp1_input", "51000\n")
	w(sys, "class/hwmon/hwmon1/name", "nct6798\n")
	w(sys, "class/hwmon/hwmon1/temp1_label", "System\n")
	w(sys, "class/hwmon/hwmon1/temp1_input", "35500\n")
	w(sys, "class/hwmon/hwmon2/name", "nvme\n")
	w(sys, "class/hwmon/hwmon2/temp1_label", "Composite\n")
	w(sys, "class/hwmon/hwmon2/temp1_input", "64000\n")

	sensors := findTemperatureSensors(sys)
	defer sensors.close()
	if got := string(sensors.sample().appendJSON(nil)); got != `,"temperatures":{"cpuC":51.0,"boardC":35.5}` {
		t.Fatalf("unexpected temperatures JSON: %s", got)
	}
}

// TestLegacyK10tempTemperature mirrors an AMD A6-6310 (family 16h): k10temp
// reports temp1 without a label, the unlabeled acpitz zone becomes acpiC.
func TestLegacyK10tempTemperature(t *testing.T) {
	sys := t.TempDir()
	w(sys, "class/hwmon/hwmon0/name", "acpitz\n")
	w(sys, "class/hwmon/hwmon0/temp1_input", "51000\n")
	w(sys, "class/hwmon/hwmon3/name", "fam15h_power\n")
	w(sys, "class/hwmon/hwmon4/name", "k10temp\n")
	w(sys, "class/hwmon/hwmon4/temp1_input", "51125\n")

	sensors := findTemperatureSensors(sys)
	defer sensors.close()
	if got := string(sensors.sample().appendJSON(nil)); got != `,"temperatures":{"cpuC":51.1,"acpiC":51.0}` {
		t.Fatalf("unexpected temperatures JSON: %s", got)
	}
}

// TestZenK10tempIgnoresUnlabeledExtras keeps Zen CPUs on Tctl only.
func TestZenK10tempIgnoresUnlabeledExtras(t *testing.T) {
	sys := t.TempDir()
	w(sys, "class/hwmon/hwmon0/name", "k10temp\n")
	w(sys, "class/hwmon/hwmon0/temp1_label", "Tctl\n")
	w(sys, "class/hwmon/hwmon0/temp1_input", "48000\n")
	w(sys, "class/hwmon/hwmon0/temp3_label", "Tccd1\n")
	w(sys, "class/hwmon/hwmon0/temp3_input", "60000\n")

	sensors := findTemperatureSensors(sys)
	defer sensors.close()
	if got := string(sensors.sample().appendJSON(nil)); got != `,"temperatures":{"cpuC":48.0}` {
		t.Fatalf("unexpected temperatures JSON: %s", got)
	}
}

// TestACPIOnlyTemperature keeps a lone ACPI zone out of cpuC and boardC, and
// a CPU-labeled acpitz zone stays a CPU sensor.
func TestACPIOnlyTemperature(t *testing.T) {
	sys := t.TempDir()
	w(sys, "class/hwmon/hwmon0/name", "acpitz\n")
	w(sys, "class/hwmon/hwmon0/temp1_input", "40000\n")
	w(sys, "class/hwmon/hwmon0/temp2_input", "45500\n")
	w(sys, "class/hwmon/hwmon1/name", "acpitz\n")
	w(sys, "class/hwmon/hwmon1/temp1_label", "CPU\n")
	w(sys, "class/hwmon/hwmon1/temp1_input", "60000\n")

	sensors := findTemperatureSensors(sys)
	defer sensors.close()
	if got := string(sensors.sample().appendJSON(nil)); got != `,"temperatures":{"cpuC":60.0,"acpiC":45.5}` {
		t.Fatalf("unexpected temperatures JSON: %s", got)
	}
}
