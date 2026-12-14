package charter

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// architect_reads is a machine's key, as architect_grants is: written in a
// charter, it is refused and told where it belongs.
func TestCharterTomlRefusesTheReads(t *testing.T) {
	_, err := Parse([]byte(head + "architect_reads = [\"/x\"]\n"))
	if err == nil || !strings.Contains(err.Error(), "sets architect_reads, which is a fact about one machine") || !strings.Contains(err.Error(), "config.toml") {
		t.Errorf("architect_reads in a charter: %v", err)
	}
}

// readsMachine is a config root with saasy's own six folders of the
// session, a grant and a read there, a read named through a link, one that
// is not there, and a grant and a read whose real location a rule cannot
// carry, and in, a path's real location.
type readsMachine struct {
	p                                     config.Paths
	grant, read, linked, gone, odd, oddly string
	in                                    func(string) string
}

func newReadsMachine(t *testing.T) readsMachine {
	t.Helper()
	base := t.TempDir()
	real, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	m := readsMachine{
		p:     config.Paths{Root: filepath.Join(base, "root")},
		grant: filepath.Join(base, "code"), read: filepath.Join(base, "library"), linked: filepath.Join(base, "library-link"),
		gone: filepath.Join(base, "gone"), odd: filepath.Join(base, "code (old)"), oddly: filepath.Join(base, "bibliothèque"),
		in: func(path string) string { return filepath.Join(real, strings.TrimPrefix(path, base)) },
	}
	for _, dir := range []string{m.p.Workspace("town"), m.p.Studio("town"), m.p.Architect("town"), m.p.Charter("town"), m.p.Records("town"), m.p.Pulls("town"), m.p.ConfigDir(), m.grant, m.read, m.odd, m.oddly} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(m.read, m.linked); err != nil {
		t.Fatal(err)
	}
	return m
}

// grants are the machine's grants then its reads, as the config hands them.
func (m readsMachine) grants() []config.Grant {
	return config.Project{ArchitectGrants: []string{m.grant, m.odd}, ArchitectReads: []string{m.linked, m.gone, m.oddly, m.read}}.Grants()
}

// The session is handed saasy's own six, the pulls folder after the
// machine's records, then each grant, then each read, each by its real
// location, none twice; one not there is missing; a grant or
// a read whose real location holds a character a rule cannot carry is left
// out, named with where it leads, the characters, and whether it is a read,
// and warned of with what mends it. The floor judges each as the session's
// folders do: it closes each read handed and the agent folders of each grant
// handed, the pulls folder the first of its reads, and names nothing of a
// folder left out.
func TestTheSessionIsHandedTheReadsAfterTheGrants(t *testing.T) {
	m := newReadsMachine(t)
	folders, err := SessionFolders(m.p, "town", m.grants())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{m.in(m.p.Studio("town")), m.in(m.p.Architect("town")), m.in(m.p.Charter("town")), m.in(m.p.Records("town")), m.in(m.p.Pulls("town")), m.in(m.p.ConfigDir()), m.in(m.grant), m.in(m.read)}
	if !slices.Equal(folders.Add, want) || !slices.Equal(folders.Missing, []string{m.gone}) {
		t.Errorf("SessionFolders = %q, missing %q; want %q, missing %q", folders.Add, folders.Missing, want, []string{m.gone})
	}
	left := []LeftOut{
		{Folder: m.odd, Real: m.in(m.odd), Characters: "()"},
		{Folder: m.oddly, Real: m.in(m.oddly), ReadOnly: true, Characters: "è"},
	}
	if !slices.Equal(folders.LeftOut, left) {
		t.Errorf("left out %+v, want %+v", folders.LeftOut, left)
	}
	for i, says := range [][]string{
		{"the grant " + m.odd, "holds '(', ')', which a permission rule cannot carry as written", "is not handed it. Move the folder to a plainer path, or take it out of the project's architect_grants in the machine's config"},
		{"the read " + m.oddly, "holds 'è'", "take it out of the project's architect_reads"},
	} {
		for _, want := range says {
			if !strings.Contains(left[i].Warning(), want) {
				t.Errorf("the warning of %s does not say %q: %s", left[i].Folder, want, left[i].Warning())
			}
		}
	}
	if linked := (LeftOut{Folder: "/a/b", Real: "/c/(d)", Characters: "()"}).Warning(); !strings.Contains(linked, "the grant /a/b, which leads to /c/(d), holds") {
		t.Errorf("the warning of a folder led there by a link: %s", linked)
	}

	floor, err := policy.ArchitectFloor(m.p, "town", nil, "", m.grants()...)
	if err != nil {
		t.Fatalf("the floor with a folder a rule cannot carry: %v", err)
	}
	if !slices.Equal(floor.Reads, []string{m.in(m.p.Pulls("town")), m.in(m.read)}) || !slices.Contains(floor.DenyWrite, m.in(m.read)) || !slices.Contains(floor.DenyWrite, m.in(m.grant)+"/**/.[cC][lL][aA][uU][dD][eE]") {
		t.Errorf("the floor does not close the read and the grant's agent folders: reads %q", floor.Reads)
	}
	for _, entry := range slices.Concat(floor.DenyWrite, floor.Deny) {
		for _, out := range []string{m.in(m.odd), m.in(m.oddly), m.gone} {
			if strings.Contains(entry, out) {
				t.Errorf("the floor names %s, which the session is not handed: %s", out, entry)
			}
		}
	}
}

// A grant and a read whose real location a rule cannot carry stop nothing:
// the charter's check, which every command makes at every open, renders the
// Architect's settings on this machine with no problem, and they name
// neither.
func TestTheCharterChecksBesideAFolderARuleCannotCarry(t *testing.T) {
	m := newReadsMachine(t)
	where := place{project: "town", home: filepath.Dir(m.p.Root), root: m.p.Root, grants: m.grants()}
	rendered, problems := renderWorkspace(where, "tw", Architect{}, templates.Set{}, nil)
	if len(problems) > 0 {
		t.Fatalf("the check refuses: %q", problems)
	}
	for _, out := range []string{m.in(m.odd), m.in(m.oddly), m.odd, m.oddly} {
		if bytes.Contains(rendered.settings, []byte(out)) {
			t.Errorf("the settings name %s", out)
		}
	}
	if !bytes.Contains(rendered.settings, []byte(`"`+m.in(m.read)+`"`)) || !bytes.Contains(rendered.settings, []byte(`"Edit(/`+m.in(m.read)+`/**)"`)) {
		t.Errorf("the settings do not close the read %s:\n%s", m.in(m.read), rendered.settings)
	}
}

// charter status names the grants and the reads as the config names them,
// warns of each folder left out with its mend, and notes each that is not
// there apart; --json carries each in a field of its own.
func TestStatusNamesTheReadsAndTheFoldersLeftOut(t *testing.T) {
	m := newReadsMachine(t)
	folders, err := SessionFolders(m.p, "town", m.grants())
	if err != nil {
		t.Fatal(err)
	}
	st := Status{Charter: "/c", AddDirs: folders.Add, Grants: []string{m.grant, m.odd}, Reads: []string{m.linked, m.gone, m.oddly, m.read}, Missing: folders.Missing, LeftOut: folders.LeftOut}
	var shown bytes.Buffer
	printStatus(&shown, cli.Palette{}, st)
	for _, want := range []string{
		"  grants   " + m.grant + ", " + m.odd + " (the session reads and writes them)\n",
		"  reads    " + m.linked + ", " + m.gone + ", " + m.oddly + ", " + m.read + " (the session reads them alone: its floor closes them to writes)\n",
		"  warning: " + folders.LeftOut[0].Warning() + "\n",
		"  warning: " + folders.LeftOut[1].Warning() + "\n",
		"  note: " + m.gone + " is not there, and `saasy architect` does not hand it to the session\n",
	} {
		if !strings.Contains(shown.String(), want) {
			t.Errorf("status does not say %q:\n%s", want, shown.String())
		}
	}
	if strings.Contains(shown.String(), "note: "+m.odd) || strings.Contains(shown.String(), "note: "+m.oddly) {
		t.Errorf("status notes a folder left out as one not there:\n%s", shown.String())
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Grants  []string `json:"grants"`
		Reads   []string `json:"reads"`
		Missing []string `json:"missing"`
		LeftOut []struct {
			Folder     string `json:"folder"`
			Real       string `json:"real"`
			ReadOnly   bool   `json:"read_only"`
			Characters string `json:"characters"`
		} `json:"left_out"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Grants, st.Grants) || !slices.Equal(got.Reads, st.Reads) || !slices.Equal(got.Missing, []string{m.gone}) || len(got.LeftOut) != 2 ||
		got.LeftOut[1].Folder != m.oddly || got.LeftOut[1].Real != m.in(m.oddly) || !got.LeftOut[1].ReadOnly || got.LeftOut[1].Characters != "è" {
		t.Errorf("--json: %+v", got)
	}
}
