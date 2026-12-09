package ticket

import (
	"fmt"
	"strings"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// LatestPull is the one rule by which the daemon's poll and `saasy review`
// take a ticket's pull request: the run of saasy's last comment on the
// ticket that carries a run (Ticket.LatestRun), which must also be the
// ticket's newest record in the run files (Store.LatestRun), of the ticket's
// Builder and of the project, naming a pull request of the repository the
// Builder's remote in the charter names, whose head the host answers as the
// ticket's own branch, the record's, in the pull request's own repository.
// The poll asks Unheld before it reads the charter and Elsewhere once it
// has, so that a host with no adapter costs no read of it; `saasy review`
// asks both before any read of the host and before gh. Both ask OtherHead
// once the host has answered the pull request, before anything is done with
// it.
type LatestPull struct {
	Ticket *Ticket
	// Record is the ticket's newest record in the run files, nil for none.
	Record *RunRecord
	// Project is the project whose records they are.
	Project string
	// Redact, where set, is the caller's redaction, which a branch's and a
	// repository's name in OtherBranch's and OtherHead's reasons go through
	// after the take's filter and before their cut, so that no cut leaves a
	// secret's prefix: the run's, which makes each name printable by its own
	// whole filter before it takes its secrets out, a default-ignorable rune
	// and a variation selector made spaces, which the take's filter leaves;
	// nil for none.
	Redact func(string) string
}

// Unheld says why the ticket's latest run is not one saasy acts on, with the
// way out, or "" when it is: the run of the ticket's comments is the
// record's, which names a pull request and is of the project and of the
// ticket's Builder. A ticket with neither a run in its comments nor a record
// is no run's, and "" is said of it too. A run is said through the filter the
// take says a record's ID through, since the comments and the record are text
// a person can edit, and nothing else of the record's text is said.
func (l LatestPull) Unheld() string {
	t, rec := l.Ticket, l.Record
	run := t.LatestRun()
	named := "no run"
	if run != "" {
		named = "run " + vcs.Printable(run, 80)
	}
	settle := l.settle()
	if rec == nil {
		if run == "" {
			return ""
		}
		return fmt.Sprintf("its comments name %s as its latest, and the run files hold no record of the ticket; %sthat run's record is mended", named, settle)
	}
	id := vcs.Printable(rec.RunID, 80)
	switch {
	case rec.RunID != run:
		return fmt.Sprintf("its comments name %s as its latest, and its newest record in the run files is run %s; %sthe records are mended so the two agree", named, id, settle)
	case rec.PRURL == "":
		return fmt.Sprintf("its latest run %s names no pull request in its record; %sthe record's pr_url is mended to name it", id, settle)
	case rec.Project != l.Project:
		return fmt.Sprintf("its latest run %s is recorded for another project than %s; %sthe record is mended", id, l.Project, settle)
	case rec.Builder != t.To:
		return fmt.Sprintf("its latest run %s is recorded for another builder than the ticket's, %s; %sthe record is mended", id, t.To, settle)
	}
	return ""
}

// settle is the way out of a ticket the poll leaves alone, before what is to
// be mended for its reason.
func (l LatestPull) settle() string {
	return fmt.Sprintf("it is left alone until it is set done or failed by hand once its pull request is settled (`saasy ticket update %s --status done`), or until ", l.Ticket.ID)
}

// Elsewhere says why the pull request the record names, by its pr_url, is not
// on the ticket's Builder's repository, whose remote in the charter is
// remote, or "" when it is: the same host, owner, and name, the last two
// whatever their case, as the hosts take them. The URL is parsed here
// (codehost.ParsePullURL), so that the repository held is the one the record
// names and no other a caller could hand in; one that does not parse is said
// as such, and not repeated. A record is text a person can edit, and no other
// repository is asked or posted on at its say-so.
func (l LatestPull) Elsewhere(remote string) string {
	builder := l.Ticket.To
	if l.Record == nil {
		return "the ticket has no record in the run files to name a pull request"
	}
	repo, _, err := codehost.ParsePullURL(l.Record.PRURL)
	if err != nil {
		return fmt.Sprintf("the record's pr_url does not parse: %v", err)
	}
	own, err := codehost.ParseRemote(remote)
	if err != nil {
		return fmt.Sprintf("builder %s's remote names no repository on a code host: %v", builder, err)
	}
	if repo.Host != own.Host || !strings.EqualFold(repo.Owner, own.Owner) || !strings.EqualFold(repo.Name, own.Name) {
		return fmt.Sprintf("the record names a pull request of %s/%s, and builder %s's remote is %s/%s", repo.Host, repo, builder, own.Host, own)
	}
	return ""
}

// saidBranch bounds a branch's name in a reason, in runes.
const saidBranch = 120

// OtherBranch says why head, the branch the host answers as the head of the
// pull request the record names (codehost.PullState.HeadBranch), is not the
// ticket's own, with the way out, or "" when it is: agent/<builder>/<ticket>,
// with or without a slug, under the ticket's own Builder (vcs.TicketBranchOf),
// and the latest record's branch, which keeps the slug of the title the run
// had. The head is the host's fact against every writer of the records, so a
// pull request of another ticket's branch, another Builder's, or another
// title's moves nothing of this one. It is compared exactly; the reason names
// it and the record's branch through the take's filter (vcs.Printable) and
// the caller's redaction, and then cuts them, and the caller says the whole
// through the one-line filter (run.Printable), which this package cannot
// import.
func (l LatestPull) OtherBranch(head string) string {
	t, rec := l.Ticket, l.Record
	if rec == nil {
		return "the ticket has no record in the run files to name its branch"
	}
	said := fmt.Sprintf("the host answers the pull request's head as branch %s, and the latest record's branch is %s", l.say(head, saidBranch), l.say(rec.Branch, saidBranch))
	switch {
	case !vcs.TicketBranchOf(head, t.To, t.ID):
		return fmt.Sprintf("%s: the head is no branch of ticket %s under its builder %s, agent/%s/%s with or without a slug; %sthe record's pr_url is mended to name the ticket's own pull request", said, t.ID, t.To, t.To, t.ID, l.settle())
	case head != rec.Branch:
		return fmt.Sprintf("%s: the head is a branch of the ticket, and not the one its latest run pushed; %sthe record's pr_url or branch is mended so the two agree", said, l.settle())
	}
	return ""
}

// saidRepo bounds a repository's owner/name in a reason, in runes: an
// owner's thirty-nine, the slash, and a name's hundred.
const saidRepo = 140

// OtherHead says why the head the host answers for the pull request the
// record names is not the ticket's own, with the way out, or "" when it is:
// on the ticket's own branch (OtherBranch), and in the pull request's own
// repository, held by the host's ID of each (codehost.PullState.HeadRepoID
// against BaseRepoID), which a repository keeps when it is renamed or
// transferred, so that a fork's branch of the same name moves nothing and a
// renamed repository's own branch is not taken for a fork's. The record's URL
// is held to the Builder's repository by Elsewhere. A head whose repository
// the host does not give at all (HeadRepo "" and HeadRepoID 0, as GitHub
// answers once it is deleted) is held by its branch alone; one the host names
// in part, a name with no ID or an ID with no name (an adapter gives the two
// together, or neither), is left alone, since which repository it is cannot
// be told. The head's owner/name is the host's text: the reason names it as
// OtherBranch names a branch, and the caller says the whole through the
// one-line filter.
func (l LatestPull) OtherHead(pr codehost.PullState) string {
	if why := l.OtherBranch(pr.HeadBranch); why != "" {
		return why
	}
	switch named, id := pr.HeadRepo != "", pr.HeadRepoID != 0; {
	case !named && !id:
		return ""
	case !named || !id:
		return fmt.Sprintf("the host answers the pull request's head as branch %s of repository %s with the ID %d: the host's answer names the head's repository in part, so whether it is the pull request's own repository or a fork cannot be told; %sthe host answers the head's repository by its name and its ID together",
			l.say(pr.HeadBranch, saidBranch), l.say(pr.HeadRepo, saidRepo), pr.HeadRepoID, l.settle())
	case pr.HeadRepoID == pr.BaseRepoID:
		return ""
	}
	return fmt.Sprintf("the host answers the pull request's head as branch %s of repository %s, another repository than the pull request's own: the head is a branch of the ticket's name in a fork, and not the ticket's own; %sthe record's pr_url is mended to name the ticket's own pull request",
		l.say(pr.HeadBranch, saidBranch), l.say(pr.HeadRepo, saidRepo), l.settle())
}

// say is a branch's or a repository's name as a reason says it, "none" for
// no name: through the take's filter, then the caller's redaction where it
// gives one, its own filter with it (Redact), and only then cut to max runes,
// since a cut before the redaction could leave a secret's prefix, which no
// search finds.
func (l LatestPull) say(name string, max int) string {
	if name == "" {
		return "none"
	}
	if l.Redact == nil {
		return vcs.Printable(name, max)
	}
	return vcs.Printable(l.Redact(vcs.Printable(name, len(name))), max)
}
