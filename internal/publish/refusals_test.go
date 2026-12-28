package publish

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The secret holds a quote and a backslash, so that one looked for only once
// the line is escaped is not found.
func TestAPublicationNotMadeKeepsACodeAndSaysNoSecret(t *testing.T) {
	t.Parallel()
	const secret = `ghp_a"quote\and-more-0123456789`
	r := &redactor{secrets: run.Secrets{GitHub: runner.Secret(secret)}}
	busy := &run.RepositoryBusyError{Err: cli.WithHint("", errors.New("the checkout is moved by run "+secret), ". ", "Run saasy publish again once that one has made its clone")}
	for _, row := range []struct {
		name          string
		err           error
		code          string
		message, hint string
	}{
		{"no code inside", errors.New("git said " + secret), "publication-not-made", "git said [", ""},
		{"a hint with no code", cli.WithHint("", errors.New("the line is held"), ": ", "take "+secret+" out"), "publication-not-made", "the line is held", "take ["},
		{"a code inside", fmt.Errorf("bringing the checkout up: %w", busy), "repository-busy", "bringing the checkout up: the checkout is moved by run [", "Run saasy publish again"},
	} {
		var stderr, text bytes.Buffer
		err := r.notMade(row.err)
		status := cli.Fail(&cli.Output{JSON: true, Stderr: &stderr}, err)
		var got map[string]map[string]string
		if jerr := json.Unmarshal(stderr.Bytes(), &got); jerr != nil {
			t.Fatalf("%s: %v in %q", row.name, jerr, stderr.String())
		}
		said := got["error"]
		if status != 2 || said["code"] != row.code || !strings.HasPrefix(said["message"], row.message) || !strings.HasPrefix(said["hint"], row.hint) || (said["hint"] == "") != (row.hint == "") {
			t.Errorf("%s: status %d, %v, want %+v", row.name, status, said, row)
		}
		if status := cli.Fail(&cli.Output{Stderr: &text}, err); status != 2 || text.String() != "error: "+r.text(row.err.Error())+"\n" {
			t.Errorf("%s, without --json: status %d, %q", row.name, status, text.String())
		}
		for form, whole := range map[string]string{"--json": stderr.String() + said["message"] + said["hint"], "text": text.String()} {
			if strings.Contains(whole, "and-more-0123456789") || !strings.Contains(whole, "removed]") {
				t.Errorf("%s, %s: the secret is said: %s", row.name, form, whole)
			}
		}
	}
}

func TestAReportNotPrintedNamesTheDryRunThatShowsHowTheWorkEnded(t *testing.T) {
	t.Parallel()
	const same = "the same command with --dry-run"
	for _, row := range []struct {
		outcome string
		dry     bool
		want    string
	}{
		{Published, false, "saasy publish --dry-run: it says that 5678000000 is published"},
		{Recorded, false, "saasy publish --dry-run: it says that 5678000000 is published"},
		{Recorded, true, same},
		{WouldPublish, true, same},
		{Nothing, false, same},
		{Found, false, same},
	} {
		if hint := shownBy(&Report{Outcome: row.outcome, DryRun: row.dry, Merge: mergeID("5678")}); !strings.Contains(hint, row.want) {
			t.Errorf("%s, a dry run %v: %q, want %q", row.outcome, row.dry, hint, row.want)
		}
	}
}

func mergeID(head string) string { return head + strings.Repeat("0", 40-len(head)) }

func TestARefusalOfAMergeSaysWhatToDoAsItsHint(t *testing.T) {
	t.Parallel()
	oldest := mergeID("5678")
	history := []string{mergeID("abcdef13"), mergeID("abcdef12"), oldest, mergeID("9abc")}
	through := func(named string, first bool) error {
		_, err := covering(history, oldest, named, first)
		return err
	}
	_, nothingLeft := covering(history, "", "abcdef12", false)
	_, _, _, noTicket := lineOf(nil, nil, oldest, nil, flags{})
	_, _, _, twoTickets := lineOf(nil, nil, oldest, []string{"qa-1", "qa-2"}, flags{})
	for _, row := range []struct {
		name          string
		err           error
		message, hint string
		join          string
	}{
		{"a prefix of two merges", through("abcdef1", false), "names 2 commits", "give more of the merge's ID", ": "},
		{"the first publication", through("abcdef12", true), "first publication", "saasy publish without --through publishes 5678", ": "},
		{"a merge published before", through("9abc", false), "comes before", "--through names a later merge", ": "},
		{"the oldest merge not yet published", through("5678", false), "publishes without it", "--through names a later merge", ": "},
		{"a commit off the branch", through("0123456", false), "names no commit", "it names one after 5678", ": "},
		{"no merge left to publish", nothingLeft, "is published already", "", ""},
		{"a merge that names no ticket", noTicket, "names no ticket", "--line and --kind, both", ", so "},
		{"a merge that names two tickets", twoTickets, "carries 2", "", ""},
	} {
		v := cli.ValuesUnder(CodeNotMade, row.err)
		if v.Code != CodeNotMade || !strings.Contains(v.Message, row.message) || !strings.HasSuffix(v.Message, ". Nothing is published") || !strings.Contains(v.Hint, row.hint) || (v.Hint == "") != (row.hint == "") {
			t.Errorf("%s: %+v, want %+v", row.name, v, row)
		}
		if whole := strings.TrimSuffix(v.Message, ". Nothing is published") + row.join + v.Hint + ". Nothing is published"; whole != row.err.Error() {
			t.Errorf("%s: the message and the hint are %q, and the sentence %q", row.name, whole, row.err)
		}
	}
}

func TestARefusalOfAFlagOrOfTheRecordsSaysWhatToDoAsItsHint(t *testing.T) {
	t.Parallel()
	cmd := newCmd(&cli.Output{}, world{})
	_, _, noneNamed := next([]string{mergeID("5678")}, []*ticket.Publication{{Merge: mergeID("9abc")}}, "github.com/org/public")
	for _, row := range []struct {
		name          string
		err           error
		message, hint string
		join          string
	}{
		{"an argument", cmd.Args(cmd, []string{"main"}), `was given ["main"]`, "--line's for a merge that names none", ": "},
		{"an empty kind", flags{kindSet: true}.check(), "--kind is empty", "it is one of added, changed", ", and "},
		{"a --through of no ID", flags{throughSet: true, through: "main"}.check(), "--through `main` is no merge's ID", "by its first 7 digits or more", ": "},
		{"records that name no merge of the branch", noneNamed, "the records hold 1 publication(s)", "Nothing is published until the Chief has looked", ". "},
	} {
		v := cli.ValuesUnder(CodeNotMade, row.err)
		if exit := (*cli.Exit)(nil); errors.As(row.err, &exit) {
			v, row.err = *exit.Values, errors.New(strings.TrimPrefix(exit.Text, "error: "))
		}
		if v.Code != "publication-not-made" || !strings.Contains(v.Message, row.message) || !strings.Contains(v.Hint, row.hint) {
			t.Errorf("%s: %+v, want %+v", row.name, v, row)
		}
		if whole := v.Message + row.join + v.Hint; whole != row.err.Error() {
			t.Errorf("%s: the message and the hint are %q, and the sentence %q", row.name, whole, row.err)
		}
	}

	// The sentence is all instruction here, so the message is beside it and
	// not cut out of it.
	err := flags{kindSet: true, kind: "later"}.check()
	v := cli.ValuesUnder(CodeNotMade, err)
	if !strings.Contains(v.Message, "--kind `later`") || strings.Contains(v.Message, "added") {
		t.Errorf("a kind that is none: the message %q", v.Message)
	}
	if kinds, ok := strings.CutPrefix(v.Hint, "give --kind "); !ok || err.Error() != "--kind `later` is not "+kinds {
		t.Errorf("a kind that is none: the hint %q, and the sentence %q", v.Hint, err)
	}
}
