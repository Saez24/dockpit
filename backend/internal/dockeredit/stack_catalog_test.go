package dockeredit

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestStackJobStepsCoverExecutor: every step the executor can report is
// in the catalogue dockpitd checks (stack spec §11.6, D4-6).
func TestStackJobStepsCoverExecutor(t *testing.T) {
	steps := StackJobSteps()
	src, err := os.ReadFile("stack_executor.go")
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]string{
		"intentCommit": intentCommit, "stackIntentNetwork": stackIntentNetwork, "stackIntentVolume": stackIntentVolume,
		"intentCreate": intentCreate, "intentVerify": intentVerify, "intentStart": intentStart,
		"intentStartExisting": intentStartExisting, "intentRestart": intentRestart, "intentStop": intentStop,
		"intentRename": intentRename, "StackPhaseNetworks": StackPhaseNetworks, "StackPhaseVolumes": StackPhaseVolumes,
		"StackPhaseServices": StackPhaseServices, "StackStepCreateFolders": StackStepCreateFolders,
	}
	re := regexp.MustCompile(`step: ("([a-z_]+)"|([A-Za-z]+))|stackStep\(ctx, j, sv, ([A-Za-z]+)`)
	n := 0
	var code []string
	for _, line := range strings.Split(string(src), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "//") {
			code = append(code, line)
		}
	}
	for _, m := range re.FindAllStringSubmatch(strings.Join(code, "\n"), -1) {
		step := m[2]
		// "intent" is stackStep's own parameter: its call sites are matched.
		if name := m[3] + m[4]; name == "intent" {
			continue
		} else if name != "" {
			v, ok := consts[name]
			if !ok {
				t.Errorf("step constant %s unknown to this test", name)
				continue
			}
			step = v
		}
		n++
		if !slices.Contains(steps, step) {
			t.Errorf("executor step %q missing from StackJobSteps", step)
		}
	}
	if n < 10 {
		t.Errorf("only %d steps found; pattern outdated?", n)
	}
	for _, l := range [][]string{StackJobNotes(), StackJobMessages(), StackJobCodes(), StackJobPhases(), StackServicePhases()} {
		if len(l) == 0 {
			t.Error("empty catalogue")
		}
	}
}
