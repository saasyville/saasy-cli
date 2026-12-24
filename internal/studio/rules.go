package studio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The end of a sync that goes through: the commit it leaves the studio at is
// pushed, then kept as the one this machine last synced, which puts the
// project's rules of that commit in force here, and the workspace's AGENTS.md
// is written anew with them. A refused sync returns before any of it.

// syncCommit is the one commit of a sync: its ID, read once, right after the
// sync has made it or found nothing to commit, "" for a studio with none; made,
// whether the sync made it; and atOrigin, whether origin has it, once the push
// is over. The push and the rules put in force go by the ID and never by HEAD,
// which a person or another sync may move to a commit nothing has checked while
// they run.
type syncCommit struct {
	repo           vcs.Repo
	id             string
	made, atOrigin bool
}

// Unpushed and Push are the studio's repository as pushPending takes it, at
// this commit.
func (c syncCommit) Unpushed(ctx context.Context) (int, error) {
	if c.id == "" {
		return 0, nil
	}
	return c.repo.UnpushedAt(ctx, c.id)
}

func (c syncCommit) Push(ctx context.Context) error { return c.repo.PushCommit(ctx, c.id) }

// done says what the sync has done already, for the error of a step after the
// commit: a person who reads the error alone would take the studio for one
// that nothing has changed.
func (c syncCommit) done() string {
	said := "the studio's changes are committed as " + c.id
	if !c.made {
		said = "the studio had nothing to commit, and is at " + c.id
	}
	switch {
	case c.repo.Origin == "":
		return said + ", with no origin to push it to"
	case c.atOrigin:
		return said + ", which is pushed: origin has it"
	}
	return said + ", which is not pushed: origin is not known to have it, and the next sync pushes it"
}

// inForce is what a sync that went through did to the project's rules: the
// commit it kept, "" for a studio with none; now, that commit's rules; what
// changed since the commit kept before, never nil; and whether either of the
// two commits holds a rule.
type inForce struct {
	commit  string
	now     []studioindex.Rule
	changes []studioindex.RuleChange
	any     bool
}

// putInForce keeps commit, the sync's own, where its rules are the bytes the
// sync checked, checked being that check's result. Where they are not, or the
// commit cannot be kept, the one kept before stays and the sync fails. Rules
// that do not read at the commit kept before are a warning and leave the
// changes unsaid, since the sync is how a person mends them.
func putInForce(ctx context.Context, commit syncCommit, checked studioindex.Result, warn *warnings) (inForce, error) {
	res := inForce{changes: []studioindex.RuleChange{}}
	if commit.id == "" {
		return res, nil
	}
	var before []studioindex.Rule
	kept, unread := commit.repo.KeptCommit(ctx, studioindex.SyncedRef)
	if unread == nil && kept != "" {
		before, unread = studioindex.RulesAt(ctx, commit.repo, kept)
	}
	now, err := studioindex.RulesAsChecked(ctx, commit.repo, commit.id, checked)
	if err == nil {
		err = commit.repo.KeepCommit(ctx, studioindex.SyncedRef, commit.id)
	}
	if err != nil {
		return res, fmt.Errorf("%s. The project's rules it holds were not put in force on this machine, where the rules in force stay as they were: %w. Run `saasy studio sync` again once what stopped it is mended: it checks the studio as it then stands", commit.done(), err)
	}
	res.commit, res.now = commit.id, now
	res.any = len(before)+len(now) > 0
	if unread != nil {
		warn.text("which of the project's rules changed since the last sync on this machine is not known: " + cli.WrittenOut(unread.Error()))
		return res, nil
	}
	res.changes = studioindex.RuleChanges(before, now)
	return res, nil
}

// warnUnpushed says, after a push that failed, that the rules just put in
// force may be in force here alone. It says nothing where origin's last commit
// this machine knows of holds the same rules, which other machines then have.
func (r inForce) warnUnpushed(ctx context.Context, repo vcs.Repo, warn *warnings) {
	var theirs []studioindex.Rule
	origin, err := repo.OriginCommit(ctx)
	if err == nil && origin != "" {
		theirs, err = studioindex.RulesAt(ctx, repo, origin)
	}
	if err == nil && len(studioindex.RuleChanges(theirs, r.now)) == 0 {
		return
	}
	warn.text("the project's rules of " + r.commit + ", the commit this sync left the studio at, are in force on this machine, and origin is not known to have them, so other machines may go by others: `saasy studio sync` pushes them")
}

// writeInstructions writes the workspace's AGENTS.md anew, that file alone,
// with the rules now in force, and returns its path and what the charter's
// commands note of it, "" where it was not written. Whatever stops it is a
// warning, which says what is left of the file: most stop it before it is
// touched, a charter that does not open among them. A project with no
// charter's clone is written no workspace, which is said only where it has
// rules to write.
func writeInstructions(ctx context.Context, p config.Paths, name string, proj config.Project, rules bool, warn *warnings) (file string, notes []string) {
	clone := charter.At(p, name, proj)
	if _, err := os.Lstat(filepath.Join(clone.Dir, ".git")); errors.Is(err, fs.ErrNotExist) && !rules {
		return "", nil
	}
	res, err := clone.WriteInstructions(ctx)
	if err != nil {
		left := "was not written anew, and stays as it was, with the project's rules as it held them"
		if half := (*charter.HalfWrittenError)(nil); errors.As(err, &half) {
			left = "was not written whole, and may be missing or cut short until the next `saasy studio sync` writes it"
		}
		warn.text("the workspace's AGENTS.md " + left + ": " + cli.WrittenOut(err.Error()))
		return "", nil
	}
	notes, warned := res.RulesSaid()
	for _, w := range warned {
		warn.text(w)
	}
	return res.Written[0], notes
}

// printRuleChanges names each change of the project's rules, in a part of the
// report of its own, and says nothing where there is none.
func printRuleChanges(w io.Writer, c cli.Palette, changes []studioindex.RuleChange) {
	if len(changes) == 0 {
		return
	}
	fmt.Fprintf(w, "  %s\n", c.Dim("what changed in the project's rules in force on this machine:"))
	for _, change := range changes {
		fmt.Fprintf(w, "    %s %s\n", c.Dim(change.Change.Words()), c.Bold(change.ID))
	}
}
