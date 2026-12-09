package run

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/scan"
)

// specGate keeps the spec it is given and fails the commit.
type specGate struct{ spec *gate.Spec }

func (g specGate) Run(_ context.Context, spec gate.Spec) (gate.Report, error) {
	*g.spec = spec
	return gate.Report{Results: []gate.Result{{Check: gate.CheckLeakScan, Detail: "a hit"}}}, nil
}

// The gate's leak scan is handed the project's ticket prefix and the
// charter's private words, from the charter the run was given.
func TestTheGateIsGivenTheChartersTicketPrefixAndPrivateWords(t *testing.T) {
	t.Parallel()
	host := &pullHost{}
	_, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	var got gate.Spec
	d := &Driver{
		Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: specGate{&got}, Project: "proj",
		Charter: &charter.Charter{Project: "proj", TicketPrefix: "qa", PrivateWords: []string{"zorblax", "a host"}},
	}
	if _, err := d.judge(a, j, j.ticket, ""); err == nil {
		t.Fatal("a gate that fails the commit fails the run")
	}
	if got.TicketPrefix != "qa" || !slices.Equal(got.PrivateWords, []string{"zorblax", "a host"}) {
		t.Errorf("the gate was given the prefix %q and the words %q", got.TicketPrefix, got.PrivateWords)
	}
}

// The studio's list is read from the folder preflight reads, as it stands;
// one that cannot be read is a preflight refusal naming its file.
func TestTheStudiosListIsReadFromThePreflightsFolder(t *testing.T) {
	t.Parallel()
	s := fixtureStudio(t)
	id := "2026-01-31" + "-the-first-choice"
	writeStudio(t, s.Dir, "blueprints/decisions/"+id+".md", "# A choice\n")
	list, err := s.ScanList("ex-3f9a1c2")
	if err != nil || !reflect.DeepEqual(list, scan.List{Decisions: []string{id}}) {
		t.Errorf("the list %+v, %v", list, err)
	}
	writeStudio(t, s.Dir, "blueprints/specs/alpha.md", "# A living spec with no front matter\n")
	var refused *PreflightError
	_, err = s.ScanList("ex-3f9a1c2")
	if !errors.As(err, &refused) || refused.Ticket != "ex-3f9a1c2" || len(refused.Problems) != 1 || refused.Problems[0].Where != "blueprints/specs/alpha.md" ||
		!strings.Contains(err.Error(), "nothing was claimed") || !strings.Contains(err.Error(), "the leak scan's list") {
		t.Errorf("a list that cannot be read: %v", err)
	}
	s.Dir = filepath.Join(t.TempDir(), "gone")
	if _, err := s.ScanList("ex-3f9a1c2"); !errors.As(err, &refused) || refused.Problems[0].Where != "." {
		t.Errorf("a missing studio: %v", err)
	}
}

// The gate's leak scan is handed the studio's list the run read, and the
// charter's old_id_forms; a run whose charter leaves the key out hands it
// none.
func TestTheGateIsGivenTheStudiosListAndTheChartersOldIDForms(t *testing.T) {
	t.Parallel()
	list := scan.List{Decisions: []string{"2026-01-02-example-choice"}, Codes: []string{"EX"}}
	for _, old := range []bool{true, false} {
		host := &pullHost{}
		_, a, j := keptWorld(t, host)
		host.pull = roundPull(a.rec.Branch)
		j.scanList = list
		var got gate.Spec
		d := &Driver{
			Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: specGate{&got}, Project: "proj",
			Charter: &charter.Charter{Project: "proj", TicketPrefix: "qa", OldIDForms: old},
		}
		if _, err := d.judge(a, j, j.ticket, ""); err == nil {
			t.Fatal("a gate that fails the commit fails the run")
		}
		if got.OldIDForms != old || !reflect.DeepEqual(got.ScanList, list) {
			t.Errorf("the gate was given old_id_forms %v (want %v) and the list %+v", got.OldIDForms, old, got.ScanList)
		}
	}
}
