package rapl

import (
	"testing"
	"time"
)

func TestReducedResolution(t *testing.T) {
	now := time.Unix(0, 0)
	reads := uint64(0)
	get := reduceResolution(func() []Counter {
		reads++
		return []Counter{{EnergyUJ: reads*100_000 + 23_456, MaxUJ: 999_999}}
	}, func() time.Time { return now })
	first := get()
	if got := first[0]; got.EnergyUJ != 100_000 || got.MaxUJ != 999_999 {
		t.Fatalf("initial counter: %+v", got)
	}
	now = now.Add(249 * time.Millisecond)
	if got := get()[0]; got.EnergyUJ != 100_000 || reads != 1 {
		t.Fatalf("read inside cache window: %+v, reads=%d", got, reads)
	}
	now = now.Add(time.Millisecond)
	if got := get()[0]; got.EnergyUJ != 200_000 || first[0].EnergyUJ != 100_000 {
		t.Fatalf("refreshed snapshot: %+v, initial=%+v", got, first[0])
	}
}
