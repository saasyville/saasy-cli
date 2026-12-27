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
func aVerdict() *FailToPassVerdict {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	return &FailToPassVerdict{
		Version: failToPassVersion, Ticket: mergedTicket, Run: mergedRunA, Builder: "api", Base: strings.Repeat("b", 40), Verified: strings.Repeat("a", 40),
		Verdict: FailToPassFinding, LaidOver: []string{"a_test.go"}, Commands: []FailToPassCommand{{Line: "make test", End: gate.BasePassed}, {Line: "make tier", End: gate.BasePassed}},
		BeganAt: at, EndedAt: at.Add(time.Minute), AppleBuildTools: []string{"/t/com.apple.dt"}, Folder: config.Paths{Root: "/r"}.FailToPassTry("proj", mergedTicket, mergedTry),
	}
}

// A verdict is read back as it was written, and no file is no verdict.
func TestAFailToPassVerdictIsReadBackAsWritten(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	if got, err := ReadFailToPassVerdict(p, "proj", mergedTicket); got != nil || err != nil {
		t.Errorf("with no file: %+v, %v", got, err)
	}
	want := aVerdict()
	if err := want.write(p, "proj"); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFailToPassVerdict(p, "proj", mergedTicket); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("read back as %+v, %v; want %+v", got, err, want)
	}
	entries, err := os.ReadDir(p.FailToPass("proj"))
	if err != nil || len(entries) != 1 {
		t.Errorf("the folder holds %v, %v; want the one file", entries, err)
	}
}

// What a verdict's file must hold is held as it is read: a file that breaks one
// rule is an error that names it, never a verdict and never none.
func TestAFailToPassVerdictsFileIsReadStrictly(t *testing.T) {
	t.Parallel()
	changed := func(change func(v *FailToPassVerdict)) string {
		v := aVerdict()
		change(v)
		raw, err := v.encode()
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	whole := changed(func(*FailToPassVerdict) {})
	const ticketLine = `  "ticket": "` + mergedTicket + `",` + "\n"
	first := func(line string) string { return strings.Replace(whole, ticketLine, line, 1) }
	bare := func(verdict FailToPassEnd, change func(v *FailToPassVerdict)) string {
		return changed(func(v *FailToPassVerdict) {
			v.Verdict, v.LaidOver, v.Commands, v.AppleBuildTools, v.Folder = verdict, nil, nil, nil, ""
			change(v)
		})
	}
	ends := func(verdict FailToPassEnd, commands ...FailToPassCommand) string {
		return changed(func(v *FailToPassVerdict) {
			if v.Verdict, v.Commands = verdict, commands; verdict == FailToPassMet {
				v.Folder = ""
			}
		})
	}
	laid := func(name string) string {
		return changed(func(v *FailToPassVerdict) { v.LaidOver = []string{"a_test.go", name} })
	}
	passed, failed := FailToPassCommand{Line: "make test", End: gate.BasePassed}, FailToPassCommand{Line: "make test", End: gate.BaseFailed}
	late, machines := FailToPassCommand{Line: "make test", End: gate.BaseTimedOut, Mend: gate.MenderChief}, FailToPassCommand{Line: "make test", End: gate.BaseNotRun, Mend: gate.MenderMachine}
	for name, c := range map[string]struct {
		content string
		whole   bool
	}{
		"a finding":            {whole, true},
		"met":                  {ends(FailToPassMet, machines, failed), true},
		"not judged":           {ends(FailToPassNotJudged, passed, late), true},
		"skipped":              {bare(FailToPassSkipped, func(v *FailToPassVerdict) { v.Skip = gate.SkipOnlyTests }), true},
		"nothing can judge it": {bare(FailToPassNotJudged, func(v *FailToPassVerdict) { v.Cannot = CannotSettings }), true},
		"no run to judge it by": {bare(FailToPassNotJudged, func(v *FailToPassVerdict) {
			v.Cannot, v.Run, v.Builder, v.Base, v.Verified = CannotNoRunMade, "", "", "", ""
		}), true},
		"the merged commit not known": {bare(FailToPassNotJudged, func(v *FailToPassVerdict) {
			v.Cannot, v.Run, v.Builder, v.Base, v.Verified = CannotMergedUnknown, "", "", "", ""
		}), true},
		"the merged commit not known, and a run named": {bare(FailToPassNotJudged, func(v *FailToPassVerdict) { v.Cannot = CannotMergedUnknown }), false},
		"an earlier commit merged":                     {bare(FailToPassNotJudged, func(v *FailToPassVerdict) { v.Cannot = CannotEarlierMerged }), true},
		"an earlier commit merged, and no run named":   {bare(FailToPassNotJudged, func(v *FailToPassVerdict) { v.Cannot, v.Run, v.Builder = CannotEarlierMerged, "", "" }), false},
		"a commit merged whose gate failed":            {bare(FailToPassNotJudged, func(v *FailToPassVerdict) { v.Cannot, v.Base, v.Verified = CannotUngatedMerged, "", "" }), true},

		"a pull request on two lines":          {changed(func(v *FailToPassVerdict) { v.Pull = "https://host-a.example/o/r/pull/1\nmet" }), false},
		"no builder left, and no commit named": {bare(FailToPassNotJudged, func(v *FailToPassVerdict) { v.Cannot, v.Base, v.Verified = CannotNoBuilder, "", "" }), true},
		"empty":                                {"", false},
		"null":                                 {"null", false},
		"cut short":                            {whole[:len(whole)/2], false},
		"two verdicts":                         {whole + whole, false},
		"a key it does not know":               {first(`  "other": 1,` + "\n" + ticketLine), false},
		"a key written twice":                  {first(`  "ticket": "ex-0000001",` + "\n" + ticketLine), false},
		"a key in other letters":               {first(strings.Replace(ticketLine, "ticket", "Ticket", 1)), false},
		"a finding with no folder":             {changed(func(v *FailToPassVerdict) { v.Folder = "" }), false},
		"not judged, with no folder": {changed(func(v *FailToPassVerdict) {
			v.Verdict, v.Commands, v.Folder = FailToPassNotJudged, []FailToPassCommand{late}, ""
		}), false},
		"met, with a folder":                   {changed(func(v *FailToPassVerdict) { v.Verdict, v.Commands = FailToPassMet, []FailToPassCommand{failed} }), false},
		"a test file with no name":             {laid(""), false},
		"a test file by an absolute path":      {laid("/a_test.go"), false},
		"a test file outside the repository":   {laid("../a_test.go"), false},
		"ended before it began":                {changed(func(v *FailToPassVerdict) { v.EndedAt = v.BeganAt.Add(-time.Second) }), false},
		"unusable settings and no commits":     {bare(FailToPassNotJudged, func(v *FailToPassVerdict) { v.Cannot, v.Base, v.Verified = CannotSettings, "", "" }), false},
		"a time-out that is the work's":        {ends(FailToPassNotJudged, FailToPassCommand{Line: "make test", End: gate.BaseTimedOut, Mend: gate.MenderWork}), false},
		"another version":                      {changed(func(v *FailToPassVerdict) { v.Version = 2 }), false},
		"another ticket's":                     {changed(func(v *FailToPassVerdict) { v.Ticket = "ex-0000001" }), false},
		"no verdict's name":                    {ends("passed", passed), false},
		"an end with no verdict":               {ends(FailToPassMachine, machines), false},
		"no run":                               {changed(func(v *FailToPassVerdict) { v.Run = "" }), false},
		"no builder":                           {changed(func(v *FailToPassVerdict) { v.Builder = "" }), false},
		"a commit cut short":                   {changed(func(v *FailToPassVerdict) { v.Base = "bbbb" }), false},
		"no times":                             {changed(func(v *FailToPassVerdict) { v.EndedAt = time.Time{} }), false},
		"no command":                           {ends(FailToPassFinding), false},
		"no test file":                         {changed(func(v *FailToPassVerdict) { v.LaidOver = nil }), false},
		"a finding with a command that failed": {ends(FailToPassFinding, passed, failed), false},
		"met with none that failed":            {ends(FailToPassMet, passed), false},
		"not judged with one that failed":      {ends(FailToPassNotJudged, late, failed), false},
		"not judged where every one passed":    {ends(FailToPassNotJudged, passed), false},
		"not judged by the machine's cause":    {ends(FailToPassNotJudged, late, machines), false},
		"a command with no mender":             {ends(FailToPassNotJudged, FailToPassCommand{Line: "make test", End: gate.BaseTimedOut}), false},
		"a command with no known end":          {ends(FailToPassNotJudged, late, FailToPassCommand{Line: "make test", End: "slept", Mend: gate.MenderWork}), false},
		"skipped for no reason":                {bare(FailToPassSkipped, func(*FailToPassVerdict) {}), false},
		"skipped for a reason not known":       {bare(FailToPassSkipped, func(v *FailToPassVerdict) { v.Skip = "tired" }), false},
		"skipped with a command":               {changed(func(v *FailToPassVerdict) { v.Verdict, v.Skip = FailToPassSkipped, gate.SkipNoTestFile }), false},
		"cannot be judged, with a command":     {changed(func(v *FailToPassVerdict) { v.Verdict, v.Cannot = FailToPassNotJudged, CannotSettings }), false},
		"no run to judge it by, and one named": {bare(FailToPassNotJudged, func(v *FailToPassVerdict) { v.Cannot = CannotNoRunMade }), false},
		"a folder that is no absolute path":    {changed(func(v *FailToPassVerdict) { v.Folder = "try" }), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := config.Paths{Root: t.TempDir()}
			path := p.FailToPassVerdict("proj", mergedTicket)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadFailToPassVerdict(p, "proj", mergedTicket)
			if (got != nil) != c.whole || (err == nil) != c.whole || err != nil && !strings.Contains(err.Error(), path) {
				t.Errorf("read as %+v, %v; want it taken: %v", got, err, c.whole)
			}
		})
	}
	p := config.Paths{Root: t.TempDir()}
	if err := os.MkdirAll(p.FailToPassVerdict("proj", mergedTicket), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFailToPassVerdict(p, "proj", mergedTicket); got != nil || err == nil {
		t.Errorf("a folder at its path is read as %+v, %v", got, err)
	}
}

// A verdict's file with a cause saasy does not know is refused, whatever else
// it holds: with its run and commits, with none, and beside a command that ran.
func TestAVerdictsFileWithACauseNotKnownIsRefused(t *testing.T) {
	t.Parallel()
	named, none := verdictOf(FailToPassNotJudged, CannotSettings), verdictOf(FailToPassNotJudged, CannotNoRunMade)
	ran := verdictOf(FailToPassNotJudged, "", commandEnded(gate.BaseTimedOut, gate.MenderChief))
	for name, v := range map[string]*FailToPassVerdict{"a run named": named, "no run named": none, "a command that ran": ran} {
		p := config.Paths{Root: t.TempDir()}
		for _, known := range []bool{true, false} {
			if !known {
				v.Cannot = "the moon was full"
			}
			raw, err := v.encode()
			if err == nil {
				err = writeKept(p.FailToPassVerdict("proj", mergedTicket), raw)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := ReadFailToPassVerdict(p, "proj", mergedTicket); (got != nil) != known || (err == nil) != known {
				t.Errorf("%s, its cause known: %v: read as %+v, %v", name, known, got, err)
			}
		}
	}
}

// A verdict is written whole or not at all: one the reader would refuse, and
// one whose place cannot be written, leave no file and no part of one, and the
// check whose verdict it was ends as the machine's, with none, its try's
// folder kept whatever the verdict was.
func TestAFailToPassVerdictIsWrittenWholeOrNotAtAll(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	broken := aVerdict()
	broken.Commands = nil
	if err := broken.write(p, "proj"); err == nil {
		t.Error("a verdict the reader refuses was written")
	}
	if _, err := os.Lstat(p.FailToPass("proj")); !os.IsNotExist(err) {
		t.Errorf("it left the folder: %v", err)
	}

	for _, end := range []gate.BaseEnd{gate.BaseFailed, gate.BasePassed} {
		m := newMerged(t)
		m.ran(mergedRunA, 0, nil)
		m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
			// A folder that is not empty stands where the file goes.
			m.plant(filepath.Join(m.f.Paths.FailToPassVerdict("proj", mergedTicket), "in the way"), "")
			return baseReported(string(end), ""), nil
		}
		got := m.f.Check(t.Context(), m.tk)
		if got.End != FailToPassMachine || got.Err == nil || got.Verdict != nil {
			t.Errorf("after a command that %s, a verdict that could not be written ended as %q, %v", end, got.End, got.Err)
		}
		dir := m.f.Paths.FailToPassTry("proj", mergedTicket, mergedTry)
		if raw, err := os.ReadFile(filepath.Join(dir, "output.log")); err != nil || len(raw) == 0 || got.Folder != dir {
			t.Errorf("after a command that %s, the try's folder is said as %q and holds %q, %v", end, got.Folder, raw, err)
		}
		entries, err := os.ReadDir(m.f.Paths.FailToPass("proj"))
		if err != nil || len(entries) != 2 {
			t.Errorf("a part of it was left beside the tries and what is in the way: %v, %v", entries, err)
		}
	}
}
