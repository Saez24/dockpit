// Package drivesmart reads a bounded snapshot from smartmontools in the root helper.
package drivesmart

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const smartctl = "/usr/sbin/smartctl"

var devicePath = regexp.MustCompile(`^/dev/(sd[a-z]{1,4}|nvme[0-9]{1,6}n[0-9]{1,6})$`)

// Reading holds the only device data allowed across the privilege boundary.
type Reading struct {
	Passed       *bool    `json:"passed,omitempty"`
	TemperatureC *float64 `json:"temperatureC,omitempty"`
}

// Reader caches a single scan across all clients. The device enumerator belongs to the root helper.
type Reader struct {
	devices func(context.Context) []string
	mu      sync.Mutex
	busy    bool
	until   time.Time
	saved   map[string]Reading
}

// New returns a rate-limited reader for devices enumerated by the helper.
func New(devices func(context.Context) []string) *Reader {
	return &Reader{devices: devices}
}

// Read returns immutable readings indexed by the device names discovered on the server.
func (r *Reader) Read(ctx context.Context) map[string]Reading {
	r.mu.Lock()
	if r.busy || time.Now().Before(r.until) {
		saved := r.saved
		r.mu.Unlock()
		return saved
	}
	r.busy = true
	r.until = time.Now().Add(time.Minute)
	saved := r.saved
	r.mu.Unlock()

	scanCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	done := make(chan map[string]Reading, 1)
	// Hold the single scan slot until the worker exits, even if a kernel call
	// ignores process cancellation past the handler's deadline.
	go r.refresh(scanCtx, done, saved)
	select {
	case readings := <-done:
		return readings
	case <-scanCtx.Done():
		return saved
	}
}

func (r *Reader) refresh(ctx context.Context, done chan<- map[string]Reading, saved map[string]Reading) {
	readings := make(map[string]Reading)
	if _, err := os.Stat(smartctl); err == nil {
		scan(ctx, r.devices(ctx), readings)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy = false
	if ctx.Err() != nil {
		done <- saved
		return
	}
	r.saved = readings
	done <- readings
}

// scan limits concurrent processes and the number of drives probed in one refresh.
func scan(ctx context.Context, devices []string, readings map[string]Reading) {
	jobs := make(chan string, min(len(devices), 64))
	for _, device := range devices[:cap(jobs)] {
		if devicePath.MatchString(device) {
			jobs <- device
		}
	}
	close(jobs)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for range min(len(jobs), 4) {
		wg.Go(func() {
			for device := range jobs {
				if ctx.Err() != nil {
					return
				}
				reading, ok := probe(ctx, device)
				if ok {
					mu.Lock()
					readings[device] = reading
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
}

// probe invokes the fixed read-only smartctl operation for a supported block device.
func probe(ctx context.Context, device string) (Reading, bool) {
	if !devicePath.MatchString(device) {
		return Reading{}, false
	}
	info, err := os.Lstat(device)
	if err != nil || info.Mode()&(os.ModeDevice|os.ModeCharDevice) != os.ModeDevice {
		return Reading{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	args := []string{"-j", "-H", "-A"}
	if strings.HasPrefix(device, "/dev/sd") {
		args = append(args, "-n", "standby")
	}
	cmd := exec.CommandContext(ctx, smartctl, append(args, "--", device)...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	cmd.WaitDelay = 250 * time.Millisecond
	var output cappedOutput
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	err = cmd.Run()
	var exit *exec.ExitError
	// smartctl reports drive health via a bitmask even when its JSON is available.
	if ctx.Err() != nil || (err != nil && (!errors.As(err, &exit) || exit.ExitCode() < 0 || exit.ExitCode()&3 != 0)) {
		return Reading{}, false
	}
	return parseReading(output.buffer.Bytes())
}

func parseReading(data []byte) (Reading, bool) {
	var result struct {
		Status struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		Temperature struct {
			Current *float64 `json:"current"`
		} `json:"temperature"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return Reading{}, false
	}
	temperature := result.Temperature.Current
	if temperature != nil && (*temperature < -40 || *temperature > 150) {
		temperature = nil
	}
	return Reading{result.Status.Passed, temperature}, result.Status.Passed != nil || temperature != nil
}

type cappedOutput struct{ buffer bytes.Buffer }

func (b *cappedOutput) Write(p []byte) (int, error) {
	if len(p) > (128<<10)-b.buffer.Len() {
		return 0, errors.New("smartctl output too large")
	}
	return b.buffer.Write(p)
}
