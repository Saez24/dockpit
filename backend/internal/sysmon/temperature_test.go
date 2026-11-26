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
