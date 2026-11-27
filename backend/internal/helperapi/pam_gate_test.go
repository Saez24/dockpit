package helperapi

import (
	"testing"
	"time"
)

func TestPAMGateBoundsAttempts(t *testing.T) {
	var gate pamGate
	now := time.Unix(10, 0)
	for range maxPAMConcurrent {
		if allowed, _ := gate.acquire(now); !allowed {
			t.Fatal("attempt rejected below concurrent limit")
		}
	}
	if allowed, report := gate.acquire(now); allowed || !report {
		t.Fatalf("first concurrent rejection: allowed=%v, report=%v", allowed, report)
	}
	if allowed, report := gate.acquire(now); allowed || report {
		t.Fatalf("repeated concurrent rejection: allowed=%v, report=%v", allowed, report)
	}
	for range maxPAMConcurrent {
		gate.release()
	}
	for range pamBurst - maxPAMConcurrent {
		if allowed, _ := gate.acquire(now); !allowed {
			t.Fatal("attempt rejected below burst limit")
		}
		gate.release()
	}
	if allowed, _ := gate.acquire(now); allowed {
		t.Fatal("attempt approved after using all burst tokens")
	}
	if allowed, _ := gate.acquire(now.Add(time.Second / pamRequestsPerSecond)); !allowed {
		t.Fatal("attempt rejected after a token refilled")
	}
}
