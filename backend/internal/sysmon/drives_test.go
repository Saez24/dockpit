package sysmon

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/drivesmart"
	"github.com/Saez24/dockpit/internal/rapl"
)

type fixtureSMART struct{}

func (fixtureSMART) PowerCounters(context.Context) ([]rapl.Counter, error) { return nil, nil }

func (fixtureSMART) DriveSMART(context.Context) (map[string]drivesmart.Reading, error) {
	passed, temperature := true, 61.0
	return map[string]drivesmart.Reading{
		"/dev/nvme0n1": {Passed: &passed, TemperatureC: &temperature},
	}, nil
}

func TestWholeDrivesAggregateLocalPartitions(t *testing.T) {
	f := newFake(t)
	for _, item := range []struct {
		name, path, device, partition string
	}{
		{"nvme0n1", "devices/pci/nvme/nvme0/nvme0n1", "259:0", ""},
		{"nvme0n1p1", "devices/pci/nvme/nvme0/nvme0n1/nvme0n1p1", "259:1", "1"},
		{"nvme0n1p2", "devices/pci/nvme/nvme0/nvme0n1/nvme0n1p2", "259:2", "2"},
		{"vda", "devices/pci/virtio/block/vda", "8:0", ""},
		{"loop0", "devices/virtual/block/loop0", "7:0", ""},
	} {
		w(f.sys, item.path+"/dev", item.device+"\n")
		w(f.sys, item.path+"/size", "1000\n")
		if item.partition != "" {
			w(f.sys, item.path+"/partition", item.partition+"\n")
		}
		class := filepath.Join(f.sys, "class/block")
		if err := os.MkdirAll(class, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../"+item.path, filepath.Join(class, item.name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("..", filepath.Join(f.sys, "devices/pci/nvme/nvme0/nvme0n1/device")); err != nil {
		t.Fatal(err)
	}
	w(f.sys, "devices/pci/nvme/nvme0/model", "Sample NVMe\n")
	w(f.sys, "devices/pci/nvme/nvme0/hwmon/hwmon3/temp1_input", "42125\n")
	w(f.proc, "self/mountinfo", "41 1 259:1 / / rw - ext4 /dev/root rw\n"+
		"42 41 259:2 / /mnt/local\\040files rw - xfs /dev/nvme0n1p2 rw\n"+
		"43 41 259:2 / /mnt/duplicate rw - xfs /dev/disk/by-label/local rw\n"+
		"44 41 0:30 / /mnt/remote rw - nfs nas:/export rw\n"+
		"45 41 7:0 / /mnt/image rw - ext4 /dev/loop0 rw\n")
	cfg := Config{Proc: f.proc, Sys: f.sys}
	called := make(chan string, 5)
	reader := NewDiskReader(cfg, func(path string) (FSStat, error) {
		called <- path
		return FSStat{Total: 100, Free: 60, Avail: 60}, nil
	}, time.Second)
	drives, err := reader.Drives(t.Context(), cfg)
	if err != nil || len(drives) != 2 {
		t.Fatalf("Drives() = %+v, %v", drives, err)
	}
	drive := drives[0]
	if drive.Device != "/dev/nvme0n1" || drive.Model != "Sample NVMe" || drive.CapacityBytes != 512000 ||
		drive.SMART != "unknown" || drive.TemperatureC == nil || *drive.TemperatureC != 42.125 {
		t.Errorf("NVMe drive = %+v", drive)
	}
	if drive.UsedBytes == nil || *drive.UsedBytes != 80 || drive.FilesystemBytes == nil || *drive.FilesystemBytes != 200 {
		t.Errorf("measured usage = %+v", drive)
	}
	if unmounted := drives[1]; unmounted.Device != "/dev/vda" || unmounted.UsedBytes != nil || unmounted.TemperatureC != nil {
		t.Errorf("unmounted drive = %+v", unmounted)
	}
	paths := map[string]bool{}
	for len(called) > 0 {
		paths[<-called] = true
	}
	if want := (map[string]bool{"/": true, "/mnt/local files": true}); !reflect.DeepEqual(paths, want) {
		t.Errorf("statfs paths = %v, want %v", paths, want)
	}

	cfg.Helper = fixtureSMART{}
	drives, err = reader.Drives(t.Context(), cfg)
	if err != nil || len(drives) != 2 {
		t.Fatalf("Drives() with SMART = %+v, %v", drives, err)
	}
	if smart := drives[0]; smart.SMART != "passed" || smart.TemperatureC == nil || *smart.TemperatureC != 42.125 {
		t.Errorf("SMART drive = %+v, want SMART status and preferred hwmon temperature", smart)
	}
}
