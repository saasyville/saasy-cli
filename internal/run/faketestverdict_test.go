package run

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
)

// aVerdict is a finding whole, as a check writes it.
func aVerdict() *FakeTestVerdict {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	return &FakeTestVerdict{
		Version: fakeTestVersion, Ticket: mergedTicket, Run: mergedRunA, Builder: "api", Base: strings.Repeat("b", 40), Verified: strings.Repeat("a", 40),
		Verdict: FakeTestFinding, LaidOver: []string{"a_test.go"}, Commands: []FakeTestCommand{{Line: "make test", End: gate.BasePassed}, {Line: "make tier", End: gate.BasePassed}},
		BeganAt: at, EndedAt: at.Add(time.Minute), AppleBuildTools: []string{"/t/com.apple.dt"}, Folder: config.Paths{Root: "/r"}.FakeTestTry("proj", mergedTicket, mergedTry),
	}
}

// A verdict is read back as it was written, and no file is no verdict.
func TestAFakeTestVerdictIsReadBackAsWritten(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	if got, err := ReadFakeTestVerdict(p, "proj", mergedTicket); got != nil || err != nil {
		t.Errorf("with no file: %+v, %v", got, err)
	}
	want := aVerdict()
	if err := want.write(p, "proj"); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFakeTestVerdict(p, "proj", mergedTicket); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("read back as %+v, %v; want %+v", got, err, want)
	}
	entries, err := os.ReadDir(p.FakeTests("proj"))
	if err != nil || len(entries) != 1 {
		t.Errorf("the folder holds %v, %v; want the one file", entries, err)
	}
}

// What a verdict's file must hold is held as it is read: a file that breaks one
// rule is an error that names it, never a verdict and never none.
func TestAFakeTestVerdictsFileIsReadStrictly(t *testing.T) {
	t.Parallel()
	changed := func(change func(v *FakeTestVerdict)) string {
		v := aVerdict()
		change(v)
		raw, err := v.encode()
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	whole := changed(func(*FakeTestVerdict) {})
	const ticketLine = `  "ticket": "` + mergedTicket + `",` + "\n"
	first := func(line string) string { return strings.Replace(whole, ticketLine, line, 1) }
	bare := func(verdict FakeTestEnd, change func(v *FakeTestVerdict)) string {
		return changed(func(v *FakeTestVerdict) {
			v.Verdict, v.LaidOver, v.Commands, v.AppleBuildTools, v.Folder = verdict, nil, nil, nil, ""
			change(v)
		})
	}
	ends := func(verdict FakeTestEnd, commands ...FakeTestCommand) string {
		return changed(func(v *FakeTestVerdict) {
			if v.Verdict, v.Commands = verdict, commands; verdict == FakeTestMet {
				v.Folder = ""
			}
		})
	}
	laid := func(name string) string {
		return changed(func(v *FakeTestVerdict) { v.LaidOver = []string{"a_test.go", name} })
	}
	passed, failed := FakeTestCommand{Line: "make test", End: gate.BasePassed}, FakeTestCommand{Line: "make test", End: gate.BaseFailed}
	late, machines := FakeTestCommand{Line: "make test", End: gate.BaseTimedOut, Mend: gate.MenderChief}, FakeTestCommand{Line: "make test", End: gate.BaseNotRun, Mend: gate.MenderMachine}
	for name, c := range map[string]struct {
		content string
		whole   bool
	}{
		"a finding":                            {whole, true},
		"met":                                  {ends(FakeTestMet, machines, failed), true},
		"not judged":                           {ends(FakeTestNotJudged, passed, late), true},
		"skipped":                              {bare(FakeTestSkipped, func(v *FakeTestVerdict) { v.Skip = gate.SkipOnlyTests }), true},
		"nothing can judge it":                 {bare(FakeTestNotJudged, func(v *FakeTestVerdict) { v.Cannot = CannotSettings }), true},
		"no run to judge it by":                {bare(FakeTestNotJudged, func(v *FakeTestVerdict) { v.Cannot, v.Run, v.Builder, v.Base, v.Verified = CannotNoRun, "", "", "", "" }), true},
		"no builder left, and no commit named": {bare(FakeTestNotJudged, func(v *FakeTestVerdict) { v.Cannot, v.Base, v.Verified = CannotNoBuilder, "", "" }), true},
		"empty":                                {"", false},
		"null":                                 {"null", false},
		"cut short":                            {whole[:len(whole)/2], false},
		"two verdicts":                         {whole + whole, false},
		"a key it does not know":               {first(`  "other": 1,` + "\n" + ticketLine), false},
		"a key written twice":                  {first(`  "ticket": "ex-0000001",` + "\n" + ticketLine), false},
		"a key in other letters":               {first(strings.Replace(ticketLine, "ticket", "Ticket", 1)), false},
		"a finding with no folder":             {changed(func(v *FakeTestVerdict) { v.Folder = "" }), false},
		"not judged, with no folder": {changed(func(v *FakeTestVerdict) {
			v.Verdict, v.Commands, v.Folder = FakeTestNotJudged, []FakeTestCommand{late}, ""
		}), false},
		"met, with a folder":                   {changed(func(v *FakeTestVerdict) { v.Verdict, v.Commands = FakeTestMet, []FakeTestCommand{failed} }), false},
		"a test file with no name":             {laid(""), false},
		"a test file by an absolute path":      {laid("/a_test.go"), false},
		"a test file outside the repository":   {laid("../a_test.go"), false},
		"ended before it began":                {changed(func(v *FakeTestVerdict) { v.EndedAt = v.BeganAt.Add(-time.Second) }), false},
		"unusable settings and no commits":     {bare(FakeTestNotJudged, func(v *FakeTestVerdict) { v.Cannot, v.Base, v.Verified = CannotSettings, "", "" }), false},
		"a time-out that is the work's":        {ends(FakeTestNotJudged, FakeTestCommand{Line: "make test", End: gate.BaseTimedOut, Mend: gate.MenderWork}), false},
		"another version":                      {changed(func(v *FakeTestVerdict) { v.Version = 2 }), false},
		"another ticket's":                     {changed(func(v *FakeTestVerdict) { v.Ticket = "ex-0000001" }), false},
		"no verdict's name":                    {ends("passed", passed), false},
		"an end with no verdict":               {ends(FakeTestMachine, machines), false},
		"no run":                               {changed(func(v *FakeTestVerdict) { v.Run = "" }), false},
		"no builder":                           {changed(func(v *FakeTestVerdict) { v.Builder = "" }), false},
		"a commit cut short":                   {changed(func(v *FakeTestVerdict) { v.Base = "bbbb" }), false},
		"no times":                             {changed(func(v *FakeTestVerdict) { v.EndedAt = time.Time{} }), false},
		"no command":                           {ends(FakeTestFinding), false},
		"no test file":                         {changed(func(v *FakeTestVerdict) { v.LaidOver = nil }), false},
		"a finding with a command that failed": {ends(FakeTestFinding, passed, failed), false},
		"met with none that failed":            {ends(FakeTestMet, passed), false},
		"not judged with one that failed":      {ends(FakeTestNotJudged, late, failed), false},
		"not judged where every one passed":    {ends(FakeTestNotJudged, passed), false},
		"not judged by the machine's cause":    {ends(FakeTestNotJudged, late, machines), false},
		"a command with no mender":             {ends(FakeTestNotJudged, FakeTestCommand{Line: "make test", End: gate.BaseTimedOut}), false},
		"a command with no known end":          {ends(FakeTestNotJudged, late, FakeTestCommand{Line: "make test", End: "slept", Mend: gate.MenderWork}), false},
		"skipped for no reason":                {bare(FakeTestSkipped, func(*FakeTestVerdict) {}), false},
		"skipped for a reason not known":       {bare(FakeTestSkipped, func(v *FakeTestVerdict) { v.Skip = "tired" }), false},
		"skipped with a command":               {changed(func(v *FakeTestVerdict) { v.Verdict, v.Skip = FakeTestSkipped, gate.SkipNoTestFile }), false},
		"cannot be judged, with a command":     {changed(func(v *FakeTestVerdict) { v.Verdict, v.Cannot = FakeTestNotJudged, CannotSettings }), false},
		"no run to judge it by, and one named": {bare(FakeTestNotJudged, func(v *FakeTestVerdict) { v.Cannot = CannotNoRun }), false},
		"a folder that is no absolute path":    {changed(func(v *FakeTestVerdict) { v.Folder = "try" }), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := config.Paths{Root: t.TempDir()}
			path := p.FakeTestVerdict("proj", mergedTicket)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadFakeTestVerdict(p, "proj", mergedTicket)
			if (got != nil) != c.whole || (err == nil) != c.whole || err != nil && !strings.Contains(err.Error(), path) {
				t.Errorf("read as %+v, %v; want it taken: %v", got, err, c.whole)
			}
		})
	}
	p := config.Paths{Root: t.TempDir()}
	if err := os.MkdirAll(p.FakeTestVerdict("proj", mergedTicket), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFakeTestVerdict(p, "proj", mergedTicket); got != nil || err == nil {
		t.Errorf("a folder at its path is read as %+v, %v", got, err)
	}
}

// A verdict is written whole or not at all: one the reader would refuse, and
// one whose place cannot be written, leave no file and no part of one, and the
// check whose verdict it was ends as the machine's, with none, its try's
// folder kept whatever the verdict was.
func TestAFakeTestVerdictIsWrittenWholeOrNotAtAll(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	broken := aVerdict()
	broken.Commands = nil
	if err := broken.write(p, "proj"); err == nil {
		t.Error("a verdict the reader refuses was written")
	}
	if _, err := os.Lstat(p.FakeTests("proj")); !os.IsNotExist(err) {
		t.Errorf("it left the folder: %v", err)
	}

	for _, end := range []gate.BaseEnd{gate.BaseFailed, gate.BasePassed} {
		m := newMerged(t)
		m.ran(mergedRunA, 0, nil)
		m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
			// A folder that is not empty stands where the file goes.
			m.plant(filepath.Join(m.f.Paths.FakeTestVerdict("proj", mergedTicket), "in the way"), "")
			return baseReported(string(end), ""), nil
		}
		got := m.f.Check(t.Context(), m.tk)
		if got.End != FakeTestMachine || got.Err == nil || got.Verdict != nil {
			t.Errorf("after a command that %s, a verdict that could not be written ended as %q, %v", end, got.End, got.Err)
		}
		dir := m.f.Paths.FakeTestTry("proj", mergedTicket, mergedTry)
		if raw, err := os.ReadFile(filepath.Join(dir, "output.log")); err != nil || len(raw) == 0 || got.Folder != dir {
			t.Errorf("after a command that %s, the try's folder is said as %q and holds %q, %v", end, got.Folder, raw, err)
		}
		entries, err := os.ReadDir(m.f.Paths.FakeTests("proj"))
		if err != nil || len(entries) != 2 {
			t.Errorf("a part of it was left beside the tries and what is in the way: %v, %v", entries, err)
		}
	}
}
