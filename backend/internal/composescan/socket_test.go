package composescan

import (
	"slices"
	"testing"

	"github.com/Saez24/dockpit/internal/compose"
)

// UR-8: use_api_socket is reported for every service, also of an inactive
// profile, with whether it is anything but literally false or empty.
func TestScanUseAPISocket(t *testing.T) {
	for value, on := range map[string]bool{
		"true": true, `"false"`: true, "{}": true, "0": true, "${X}": true, "yes": true,
		"false": false, "False": false, "": false, "null": false,
	} {
		root := t.TempDir()
		yaml := "services:\n  debug:\n    image: i\n    profiles: [d]\n    use_api_socket: " + value + "\n"
		tree(t, root, map[string]string{"compose.yaml": yaml})
		res, err := scan(t.Context(), fakeResolve(map[string]string{"X": "false"}), "5.8.0", root, "compose.yaml",
			[]byte(yaml))
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		want := compose.KeyUse{Service: "debug", Key: "use_api_socket", On: on}
		if !slices.Contains(res.keys, want) {
			t.Errorf("%q: keys = %+v, want %+v", value, res.keys, want)
		}
	}
}
