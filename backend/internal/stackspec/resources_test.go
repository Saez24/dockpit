package stackspec

import (
	"testing"
	"time"
)

func TestStrictResourceNumbers(t *testing.T) {
	for _, value := range []string{"0x10", "0o7", "+5", "1_000", "1e3", ".inf", ".nan", "010", "9999999999999g", "99999999999999g"} {
		if _, ok := parseSize(value); ok {
			t.Errorf("invalid size accepted: %q", value)
		}
	}
	if got, ok := parseSize("8MB"); !ok || got != 8<<20 {
		t.Errorf("8MB -> (%d, %t)", got, ok)
	}
	if got, ok := swapSize("-1"); !ok || got != -1 {
		t.Errorf("swap -1 -> (%d, %t)", got, ok)
	}
	if _, ok := swapSize("-2"); ok {
		t.Error("negative swap size accepted")
	}
	for _, value := range []string{"1000", "0.0000000001", "-1"} {
		if _, ok := parseCPUs(value); ok {
			t.Errorf("invalid CPU count accepted: %q", value)
		}
	}
	if got, ok := parseCPUs("1.5"); !ok || got != 1_500_000_000 {
		t.Errorf("1.5 CPUs -> (%d, %t)", got, ok)
	}
	for _, value := range []string{"1h1m1s1ms1us", "999999h", "1h1us"} {
		if _, ok := parseDuration(value, time.Hour); ok {
			t.Errorf("invalid duration accepted: %q", value)
		}
	}
	const duration = time.Hour + time.Minute + time.Second + time.Millisecond
	if got, ok := parseDuration("1h1m1s1ms", 2*time.Hour); !ok || got != int64(duration) {
		t.Errorf("four duration parts -> (%d, %t)", got, ok)
	}
}

func FuzzSize(f *testing.F) {
	for _, seed := range []string{"0", "2GB", "01", "9999999999999g", "-1", ".nan"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if n, ok := parseSize(value); ok && n < 0 {
			t.Fatal("negative size")
		}
	})
}

func FuzzDuration(f *testing.F) {
	for _, seed := range []string{"1h", "3m1s4ms2us", "3m1s4ms2us1s", "999999h", "-1m", ".inf"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if n, ok := parseDuration(value, time.Hour); ok && (n < 0 || n > int64(time.Hour)) {
			t.Fatal("duration outside limits")
		}
	})
}

func FuzzCPUs(f *testing.F) {
	for _, seed := range []string{"1.5", "999.999999999", "1000", "0.0000000001", "-1"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if n, ok := parseCPUs(value); ok && (n < 0 || n >= 1_000_000_000_000) {
			t.Fatal("CPU count outside limits")
		}
	})
}
