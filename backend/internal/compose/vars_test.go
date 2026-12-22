package compose

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// SC-T-3: names, values and limits.
func TestVariableRules(t *testing.T) {
	e := newEnv(t)
	e.project("web", yaml)
	for _, k := range []string{"COMPOSE_FILE", "compose_x", "Compose_", "PATH", "path", "Home", "LANG", "docker_host", "DOCKER_CONFIG"} {
		e.s.changes = limiter{limit: changeRate}
		_, err := e.setVars("alice", "web", map[string]string{k: "1"}, "")
		wantCode(t, err, CodeVariable, ReasonReserved)
	}
	for _, k := range []string{"", "1A", "A-B", "A B", "Ä", strings.Repeat("a", 129)} {
		e.s.changes = limiter{limit: changeRate}
		_, err := e.setVars("alice", "web", map[string]string{k: "1"}, "")
		wantCode(t, err, CodeVariable, ReasonName)
		_, err = e.setVars("alice", "web", nil, "", k)
		wantCode(t, err, CodeVariable, ReasonName)
	}
	for _, v := range []string{"a\x00", "a\rb", "a\nb", `a\`, `a\'b`, "\xff", strings.Repeat("a", maxValue+1)} {
		e.s.changes = limiter{limit: changeRate}
		_, err := e.setVars("alice", "web", map[string]string{"A": v}, "")
		wantCode(t, err, CodeVariable, ReasonValue)
	}
	_, err := e.setVars("alice", "web", map[string]string{"A": "1"}, "", "A")
	wantCode(t, err, CodeBadRequest)

	many := func(n, size int) map[string]string {
		m := map[string]string{}
		for i := range n {
			m["K"+strconv.Itoa(100+i)] = strings.Repeat("v", size) // 4 bytes of name
		}
		return m
	}
	if checkVars(many(maxVars, 1)) != nil || checkVars(many(maxVars+1, 1)) == nil {
		t.Error("limit of entries")
	}
	full := many(16, maxValue-4) // exactly 64 KiB
	if err := checkVars(full); err != nil {
		t.Errorf("64 KiB refused: %v", err)
	}
	full["Z"] = ""
	wantCode(t, checkVars(full), CodeVariable, ReasonLimit)
	// Within the limit of the values, but too large once encoded (L-9).
	heavy := many(16, 0)
	for k := range heavy {
		heavy[k] = strings.Repeat("\x01", maxValue-4)
	}
	e.s.changes = limiter{limit: changeRate}
	_, err = e.setVars("alice", "web", heavy, "")
	wantCode(t, err, CodeVariable, ReasonLimit)

	out, err := e.setVars("alice", "web", map[string]string{"B": "it's", "A": strings.Repeat("a", maxValue)}, "")
	if err != nil || len(out.VarsRevision) != 22 || !slices.Equal(out.Variables, []string{"A", "B"}) {
		t.Fatalf("save = %+v, %v", out, err)
	}
	same, err := e.setVars("alice", "web", map[string]string{"B": "it's"}, out.VarsRevision, "UNKNOWN")
	if err != nil || same.VarsRevision != out.VarsRevision {
		t.Errorf("no change = %+v, %v", same, err)
	}
	_, err = e.setVars("alice", "web", map[string]string{"B": "2"}, "")
	wantCode(t, err, CodeRevision)
	gone, err := e.setVars("alice", "web", nil, out.VarsRevision, "A", "B")
	if err != nil || gone.VarsRevision == out.VarsRevision || len(gone.Variables) != 0 || gone.VarsRevision == "" {
		t.Errorf("delete all = %+v, %v", gone, err)
	}
	_, err = e.reveal("alice", "web", "A")
	wantCode(t, err, CodeVariable, ReasonUnknown)
}

func TestParseDotenv(t *testing.T) {
	in := "\ufeff# c\r\n\r\nA=1\r\nB='x $y \\z'\nC=\"d e\"\n  # c\n" +
		"export D=1\nE=$x\nF=a\"b\nG=a #c\nH=\"$x\"\nI=\"a\\n\"\nJ='a'b'\nPATH=/x\nK=a\\\nnoequals\n" +
		"L=1\nL=2\nM=1\nM=$no\nN= v \nO=a#b\n=x\nP='open\n"
	entries, skipped := parseDotenv([]byte(in))
	var got []string
	for _, e := range entries {
		got = append(got, e.key+"="+e.value)
	}
	if want := []string{"A=1", `B=x $y \z`, "C=d e", "L=2", "N=v", "O=a#b"}; !slices.Equal(got, want) {
		t.Errorf("entries = %q, want %q", got, want)
	}
	var reasons []string
	for _, s := range skipped {
		reasons = append(reasons, strconv.Itoa(s.Line)+" "+s.Reason)
	}
	want := []string{"7 syntax", "8 interpolation", "9 syntax", "10 syntax", "11 interpolation", "12 syntax", "13 syntax",
		"14 reserved_name", "15 invalid_value", "16 syntax", "20 interpolation", "23 syntax", "24 syntax"}
	if !slices.Equal(reasons, want) {
		t.Errorf("skipped = %q, want %q", reasons, want)
	}
}

func TestImport(t *testing.T) {
	e := newEnv(t)
	e.project("web", yaml)
	_, err := e.importEnv("alice", "web", false)
	wantCode(t, err, CodeFileMissing)
	e.file(webDir+"/.env", "A=new\nB=2\nBAD=$x\n", 0o600)
	first, err := e.setVars("alice", "web", map[string]string{"A": "old"}, "")
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.importEnv("alice", "web", false)
	if err != nil || !slices.Equal(out.Imported, []string{"B"}) || out.VarsRevision == first.VarsRevision ||
		!slices.Equal(out.Skipped, []Skipped{{1, SkipExists}, {3, SkipInterpolation}}) {
		t.Errorf("import = %+v, %v", out, err)
	}
	if v, _ := e.reveal("alice", "web", "A"); v.Value != "old" {
		t.Errorf("A = %q without overwrite", v.Value)
	}
	out, err = e.importEnv("alice", "web", true)
	if err != nil || !slices.Equal(out.Imported, []string{"A", "B"}) {
		t.Errorf("overwrite = %+v, %v", out, err)
	}
	if v, _ := e.reveal("alice", "web", "A"); v.Value != "new" {
		t.Errorf("A = %q with overwrite", v.Value)
	}
	var many strings.Builder
	for i := range maxVars {
		many.WriteString("N" + strconv.Itoa(i) + "=1\n")
	}
	e.file(webDir+"/.env", many.String(), 0o600)
	out, err = e.importEnv("alice", "web", false)
	if err != nil || len(out.Imported) != maxVars-2 || len(out.Skipped) != 2 || out.Skipped[0].Reason != SkipLimit {
		t.Errorf("limit: %d imported, %+v, %v", len(out.Imported), out.Skipped, err)
	}
	e.file(webDir+"/.env", strings.Repeat("#", maxDotenvFile+1), 0o600)
	_, err = e.importEnv("alice", "web", false)
	wantCode(t, err, CodeFileInvalid)
}

// SC-T-4: values appear nowhere but in reveal.
func TestSecrecy(t *testing.T) {
	const marker = "MARKER_s3cr3t"
	e := newEnv(t)
	rev := e.project("web", yaml)
	var seen []any
	note := func(v any, err error) { seen = append(seen, v, err) }
	var events []AuditEvent
	ev := func() *AuditEvent { events = append(events, AuditEvent{}); return &events[len(events)-1] }
	vars, err := e.s.VarsSave(e.t.Context(), "alice", "web", VarsSaveRequest{Set: map[string]string{"A": marker}}, ev())
	note(vars, err)
	e.file(webDir+"/.env", "B="+marker+"\nC=$"+marker+"\nD=\""+marker+"\n"+marker+"\n", 0o600)
	note(e.s.VarsImport(t.Context(), "alice", "web", ImportRequest{}, ev()))
	note(e.s.Get(t.Context(), "alice", "web", ev()))
	note(e.s.List(t.Context()))
	note(e.s.Save(t.Context(), "alice", "web", SaveRequest{YAML: ptr("x"), BaseRevision: rev}, ev()))
	note(e.s.VarsSave(e.t.Context(), "alice", "web", VarsSaveRequest{Set: map[string]string{"A": marker + "2"}}, ev())) // conflict
	note(e.s.VarsSave(e.t.Context(), "alice", "web", VarsSaveRequest{Set: map[string]string{"A": marker + "\n"}}, ev()))
	note(e.s.VarsSave(e.t.Context(), "bob", "web", VarsSaveRequest{Set: map[string]string{"A": marker}}, ev()))

	out, err := e.s.VarsReveal(t.Context(), "alice", "web", "A", ev(), func(AuditEvent) error { return errors.New("disk full") })
	wantCode(t, err, CodeInternal)
	if out.Value != "" {
		t.Error("value without an audit record")
	}
	var recorded AuditEvent
	out, err = e.s.VarsReveal(t.Context(), "alice", "web", "A", ev(), func(a AuditEvent) error { recorded = a; return nil })
	if err != nil || out.Value != marker || recorded.Outcome != OutcomeSuccess || !slices.Equal(recorded.Vars, []string{"A"}) {
		t.Fatalf("reveal = %+v, %v; record %+v", out, err, recorded)
	}
	check := func(what string, data []byte) {
		if strings.Contains(string(data), marker) {
			t.Errorf("value in %s: %s", what, data)
		}
	}
	answers, _ := encodeJSON(seen)
	check("answers", answers)
	audit, _ := encodeJSON(append(events, recorded))
	check("audit events", audit)
	check("log", e.log.Bytes())
	for _, v := range seen {
		if err, ok := v.(error); ok {
			check("error", []byte(err.Error()))
		}
	}
	meta, err := os.ReadFile(e.state + "/projects/web/project.json")
	if err != nil {
		t.Fatal(err)
	}
	check("project.json", meta)
	fi, err := os.Stat(e.state + "/projects/web/vars.json")
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("vars.json: %v, %v", fi.Mode(), err)
	}
}

// composeRead reads a single-quoted line as Compose does: up to the first quote
// without a backslash, with \' as a quote.
func composeRead(line string) (key, value string, ok bool) {
	key, rest, ok := strings.Cut(line, "='")
	if !ok {
		return "", "", false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\'' && (i == 0 || rest[i-1] != '\\') {
			return key, strings.ReplaceAll(rest[:i], `\'`, `'`), i == len(rest)-1
		}
	}
	return "", "", false
}

func FuzzQuoteRoundtrip(f *testing.F) {
	for _, s := range []string{"", "a", "it's", "'", "''", `a\b`, `\\x`, "$x ${y}", ` "#" `, "ü\t"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, v string) {
		if !ValidValue(v) {
			return
		}
		line, ok := strings.CutSuffix(string(encodeEnv(map[string]string{"K": v})), "\n")
		if !ok || strings.ContainsAny(line, "\n\r\x00") {
			t.Fatalf("not one line: %q", line)
		}
		if key, got, ok := composeRead(line); !ok || key != "K" || got != v {
			t.Errorf("read back %q as %q=%q, %t", v, key, got, ok)
		}
	})
}

// Lines inside a quoted value are no variables, and nothing of them is
// reported (SC-6).
func TestParseDotenvMultiline(t *testing.T) {
	pem := "\"-----BEGIN KEY-----\nabcSECRETTAIL=\nPOSTGRES_PASSWORD=inside\n# x\n-----END KEY-----\""
	for input, want := range map[string]int{
		"TLS_KEY=" + pem:                    1,
		"export TLS_KEY=" + pem:             1,
		"TLS_KEY: " + pem:                   1,
		"TLS_KEY = " + pem:                  1,
		"PATH=" + pem:                       1,
		"A='x\nSECRETTAIL=\n'":              1,
		"A='x\\'\nSECRETTAIL=\n'":           1,
		"A=\"x\\\"\nSECRETTAIL=\n\"":        1,
		"A=\"1\" B=\"x\nSECRETTAIL=\n\"":    1,
		"A=\"x\nSECRETTAIL=\n\" B='y\n=\n'": 1,
	} {
		entries, skipped := parseDotenv([]byte(input + "\nAFTER=1"))
		if len(entries) != 1 || entries[0].key != "AFTER" || len(skipped) != want || skipped[0] != (Skipped{Line: 1, Reason: SkipSyntax}) {
			t.Errorf("%q: entries %+v, skipped %+v", input, entries, skipped)
		}
	}
	// Without an end the rest is dropped.
	entries, skipped := parseDotenv([]byte("B=1\nA=\"x\nSECRETTAIL=\nC=2"))
	if len(entries) != 1 || entries[0].key != "B" || len(skipped) != 1 || skipped[0].Line != 2 {
		t.Errorf("unclosed: entries %+v, skipped %+v", entries, skipped)
	}
}

func FuzzDotenv(f *testing.F) {
	for _, s := range []string{"A=1", "A='x'\nA=\"y\"", "export A=1", "A=$x", "\ufeffA=1\r\n", "A='", `A="`, "=", "A=1 #", "A=\\"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		entries, skipped := parseDotenv(data)
		seen := map[string]bool{}
		for _, e := range entries {
			if keyReason(e.key) != "" || !ValidValue(e.value) || seen[e.key] || e.line < 1 {
				t.Errorf("invalid entry %q=%q line %d", e.key, e.value, e.line)
			}
			seen[e.key] = true
		}
		// Nothing inside a quoted value of several lines is read.
		body := strings.NewReplacer(`"`, "", `\`, "").Replace(string(data))
		inner, one := parseDotenv([]byte("X=\"\n" + body + "\n\"\nAFTER=1"))
		if len(inner) != 1 || inner[0].key != "AFTER" || !slices.Equal(one, []Skipped{{Line: 1, Reason: SkipSyntax}}) {
			t.Errorf("open quote: %+v, %+v", inner, one)
		}
		for _, s := range skipped {
			if s.Line < 1 || !slices.Contains([]string{SkipSyntax, SkipInterpolation, SkipReserved, SkipValue}, s.Reason) {
				t.Errorf("skipped %+v", s)
			}
		}
	})
}

// A missing .env file is told apart from a missing compose file or folder.
func TestVarsImportMissing(t *testing.T) {
	for _, c := range []struct{ name, remove, reason string }{
		{"no .env", "", ReasonDotenv},
		{"no compose file", "/compose.yaml", ""},
		{"no folder", "/", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.project("web", yaml)
			const dir = "/home/alice/compose/web"
			if c.remove != "" {
				if err := os.RemoveAll(e.real(dir + c.remove)); err != nil {
					t.Fatal(err)
				}
			}
			_, err := e.importEnv("alice", "web", false)
			wantCode(t, err, CodeFileMissing, c.reason)
		})
	}
}
