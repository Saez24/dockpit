package api

import (
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

func validUpdatePreview() *dockeredit.UpdatePreviewResult {
	id := "sha256:" + updateID
	return &dockeredit.UpdatePreviewResult{
		ConfirmNonce: testNonce, ExpiresAt: time.Unix(1, 0), ConfirmName: "web",
		Impact:   dockeredit.UpdateImpact{ImageVolumesCreated: []string{"/data"}},
		Warnings: []string{dockeredit.WarnSharedTag, dockeredit.WarnImageUserRoot, dockeredit.WarnWritableHome},
		Calls:    []string{"POST /v1.44/containers/create?name=web"},
		Update: dockeredit.UpdateInfo{Ref: "docker.io/library/nginx:latest", OldImageID: id, TagImageID: id, NewImageID: id,
			RemoteDigest: id, SharedTag: dockeredit.SharedTag{Containers: []string{"other"}, Stacks: []string{"media"}},
			ImageChanges: dockeredit.ImageChanges{
				Healthcheck: &dockeredit.ListChange{New: []string{"CMD-SHELL", "a\nb"}},
				EnvNames:    &dockeredit.KeyChange{Added: []string{"X"}},
			}},
	}
}

// CU-T-18, §7.2: every list and string of the update preview is bounded.
func TestCheckUpdatePreview(t *testing.T) {
	p := validUpdatePreview()
	if err := checkUpdatePreview(p); err != nil {
		t.Fatal(err)
	}
	if p.Changes == nil || p.Impact.AnonymousVolumesKept == nil || p.Update.ImageChanges.Healthcheck.Old == nil {
		t.Errorf("nil list left: %+v", p)
	}
	long := strings.Repeat("a", 5000)
	many := make([]string, maxUpdateImageList+1)
	for i := range many {
		many[i] = "x"
	}
	for name, edit := range map[string]func(p *dockeredit.UpdatePreviewResult){
		"nonce":         func(p *dockeredit.UpdatePreviewResult) { p.ConfirmNonce = "n" },
		"name":          func(p *dockeredit.UpdatePreviewResult) { p.ConfirmName = long },
		"changes":       func(p *dockeredit.UpdatePreviewResult) { p.Changes = []dockeredit.Change{{Path: "image"}} },
		"warning":       func(p *dockeredit.UpdatePreviewResult) { p.Warnings = []string{"<b>"} },
		"call":          func(p *dockeredit.UpdatePreviewResult) { p.Calls = []string{long} },
		"ref":           func(p *dockeredit.UpdatePreviewResult) { p.Update.Ref = "a b" },
		"image id":      func(p *dockeredit.UpdatePreviewResult) { p.Update.NewImageID = "x" },
		"shared many":   func(p *dockeredit.UpdatePreviewResult) { p.Update.SharedTag.Containers = many },
		"shared stack":  func(p *dockeredit.UpdatePreviewResult) { p.Update.SharedTag.Stacks = []string{"Bad Name"} },
		"volumes many":  func(p *dockeredit.UpdatePreviewResult) { p.Impact.ImageVolumesCreated = many },
		"env names":     func(p *dockeredit.UpdatePreviewResult) { p.Update.ImageChanges.EnvNames.Added = many },
		"health string": func(p *dockeredit.UpdatePreviewResult) { p.Update.ImageChanges.Healthcheck.New = []string{long} },
		"cmd": func(p *dockeredit.UpdatePreviewResult) {
			p.Update.ImageChanges.Cmd = &dockeredit.ListChange{Old: many}
		},
		"user": func(p *dockeredit.UpdatePreviewResult) {
			p.Update.ImageChanges.User = &dockeredit.ValueChange{New: long}
		},
		"anon volume": func(p *dockeredit.UpdatePreviewResult) {
			p.Impact.AnonymousVolumesKept = []dockeredit.AnonymousVolume{{Name: "x", Target: "/a"}}
		},
	} {
		p := validUpdatePreview()
		edit(p)
		if err := checkUpdatePreview(p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
