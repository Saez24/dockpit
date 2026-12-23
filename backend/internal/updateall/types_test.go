package updateall

import (
	"fmt"
	"strings"
	"testing"
)

const nonce = "AAAAAAAAAAAAAAAAAAAAAA"

func TestDecodeApply(t *testing.T) {
	ok := `{"confirmNonce":"` + nonce + `","units":["u1","u64"],"acknowledged":[{"unit":"u1","codes":["writable_layer"]}]}`
	if _, err := DecodeApply(strings.NewReader(ok)); err != nil {
		t.Fatalf("valid: %v", err)
	}
	for name, body := range map[string]string{
		"empty":         `{}`,
		"no unit":       `{"confirmNonce":"` + nonce + `","units":[]}`,
		"short nonce":   `{"confirmNonce":"a","units":["u1"]}`,
		"unit form":     `{"confirmNonce":"` + nonce + `","units":["1"]}`,
		"unit twice":    `{"confirmNonce":"` + nonce + `","units":["u1","u1"]}`,
		"unknown field": `{"confirmNonce":"` + nonce + `","units":["u1"],"confirmName":"x"}`,
		"duplicate key": `{"confirmNonce":"` + nonce + `","units":["u1"],"units":["u2"]}`,
		"trailing":      ok + `{}`,
		"ack of other":  `{"confirmNonce":"` + nonce + `","units":["u1"],"acknowledged":[{"unit":"u2","codes":[]}]}`,
		"code form":     `{"confirmNonce":"` + nonce + `","units":["u1"],"acknowledged":[{"unit":"u1","codes":["A B"]}]}`,
		"too large":     ok + strings.Repeat(" ", MaxApplyBody),
	} {
		if _, err := DecodeApply(strings.NewReader(body)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func FuzzDecodeApply(f *testing.F) {
	f.Add(`{"confirmNonce":"` + nonce + `","units":["u1"]}`)
	f.Add(`{"units":null,"acknowledged":[{}]}`)
	f.Fuzz(func(t *testing.T, body string) {
		a, err := DecodeApply(strings.NewReader(body))
		if err != nil {
			return
		}
		if !ValidJobID(a.ConfirmNonce) || len(a.Units) == 0 || len(a.Units) > MaxUnits {
			t.Errorf("accepted %q", body)
		}
		for _, u := range a.Units {
			if !ValidUnitID(u) {
				t.Errorf("unit %q", u)
			}
		}
	})
}

// L-3: 64 units with every warning of a container fit into the body.
func TestDecodeApplyFullPlan(t *testing.T) {
	codes := `["rollback_data_compat","shared_tag","tag_points_elsewhere","origin_unverified","image_user_root",` +
		`"image_new_ports","writable_layer","host_network","writable_home","writable_bind","entrypoint_cmd"]`
	var units, acks []string
	for i := 1; i <= MaxUnits; i++ {
		units = append(units, fmt.Sprintf(`"u%d"`, i))
		acks = append(acks, fmt.Sprintf(`{"unit":"u%d","codes":%s}`, i, codes))
	}
	body := `{"confirmNonce":"` + nonce + `","units":[` + strings.Join(units, ",") + `],"acknowledged":[` +
		strings.Join(acks, ",") + `]}`
	if _, err := DecodeApply(strings.NewReader(body)); err != nil {
		t.Errorf("%d bytes: %v", len(body), err)
	}
}
