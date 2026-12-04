package dockeredit

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestDecodeStackPreview(t *testing.T) {
	revision := stackRevision([]byte(testStackYAML))
	valid := fmt.Sprintf(`{"revision":%q,"waitSeconds":10,"keepBackup":true}`, revision)
	for _, tt := range []struct {
		name, body string
		want       bool
	}{
		{"minimum", valid, true},
		{"maximum", strings.Replace(valid, ":10", ":120", 1), true},
		{"below minimum", strings.Replace(valid, ":10", ":9", 1), false},
		{"above maximum", strings.Replace(valid, ":10", ":121", 1), false},
		{"missing wait", strings.Replace(valid, `"waitSeconds":10,`, "", 1), false},
		{"bad revision", strings.Replace(valid, revision, "bad", 1), false},
		{"unknown field", strings.Replace(valid, "keepBackup", "extra", 1), false},
		{"null backup", strings.Replace(valid, "true", "null", 1), false},
		{"duplicate wait", strings.Replace(valid, ":10", `:10,"waitSeconds":30`, 1), false},
		{"oversize", valid + strings.Repeat(" ", MaxStackPreviewBody), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req, err := DecodeStackPreview(strings.NewReader(tt.body))
			if (err == nil) != tt.want {
				t.Fatalf("DecodeStackPreview error = %v, want success %t", err, tt.want)
			}
			if tt.want && (req.Revision != revision || !req.KeepBackup) {
				t.Errorf("unexpected options: %+v", req)
			}
		})
	}
}

func FuzzDecodeStackPreview(f *testing.F) {
	f.Add(fmt.Sprintf(`{"revision":%q,"waitSeconds":30}`, stackRevision([]byte(testStackYAML))))
	f.Add(`{"keepBackup":null}`)
	f.Fuzz(func(t *testing.T, body string) {
		req, err := DecodeStackPreview(strings.NewReader(body))
		if err == nil && (len(body) > MaxStackPreviewBody || !reStackRevision.MatchString(req.Revision) ||
			req.WaitSeconds < 10 || req.WaitSeconds > 120) {
			t.Errorf("invalid preview options accepted: %+v", req)
		}
	})
}

func TestStackPreviewDraft(t *testing.T) {
	s, _ := newStackService(t)
	revision := saveTestStack(t, s, testStackName)
	draft, _, err := s.stackPreviewDraft(testStackName, revision)
	if err != nil || string(draft) != testStackYAML {
		t.Fatalf("stackPreviewDraft = (%q, %v), want saved YAML", draft, err)
	}
	assertConflict := func(rev string) {
		t.Helper()
		draft, _, err := s.stackPreviewDraft(testStackName, rev)
		var failure *Error
		if draft != nil || !errors.As(err, &failure) || failure.Code != ErrCodeStackRevision {
			t.Errorf("stackPreviewDraft = (%q, %v), want revision conflict", draft, err)
		}
	}
	assertConflict(stackRevision([]byte("other draft")))
	if err := os.WriteFile(stackTestPath(s, testStackName, stackDraftFile), []byte(testStackYAML+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// §6.2 (Nachtrag 2026-11-29): a draft that no longer hashes to
	// draftRevision is a storage fault and marks the stack broken.
	draft, _, err = s.stackPreviewDraft(testStackName, revision)
	var failure *Error
	if draft != nil || !errors.As(err, &failure) || failure.Code != ErrCodeStackStorage {
		t.Errorf("stackPreviewDraft after tampering = (%q, %v), want stack_storage_invalid", draft, err)
	}
	if !s.stacks.broken[testStackName] {
		t.Error("tampered stack not marked broken")
	}
}

func TestDecodeStackValidate(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		want       bool
	}{
		{"yaml", `{"yaml":"services: {}"}`, true},
		{"empty yaml", `{"yaml":""}`, true},
		{"missing", `{}`, false},
		{"null", `{"yaml":null}`, false},
		{"unknown field", `{"yaml":"","x":1}`, false},
		{"duplicate", `{"yaml":"a","yaml":"b"}`, false},
		{"trailing", `{"yaml":""}{}`, false},
		{"too long", `{"yaml":"` + strings.Repeat("a", maxStackYAML+1) + `"}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := DecodeStackValidate(strings.NewReader(tt.body)); (err == nil) != tt.want {
				t.Errorf("DecodeStackValidate error = %v, want success %t", err, tt.want)
			}
		})
	}
}

func FuzzDecodeStackValidate(f *testing.F) {
	for _, seed := range []string{`{"yaml":"services: {}"}`, `{"yaml":"\u0000"}`, `{"yaml":1}`, `[]`, `{"YAML":"x"}`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		yaml, err := DecodeStackValidate(strings.NewReader(body))
		if err == nil && len(yaml) > maxStackYAML {
			t.Errorf("accepted %d bytes of YAML", len(yaml))
		}
	})
}
