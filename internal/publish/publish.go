package publish

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Bounds of what is read whole: the charter's file, and one file of a
// published tree, past which GitHub refuses a file anyway.
const (
	maxCharterFile = 1 << 20
	maxFile        = 100 << 20
)

// baseBranch is the branch published: every Builder's repository's base.
const baseBranch = "main"

const nothingPublished = ". Nothing is published"

// chiefLooks is the hint where no command of saasy's mends what was found.
const chiefLooks = "Nothing is published until the Chief has looked"

// workflowsDir holds a repository's GitHub Actions workflows, which an App's
// push may add, change, or remove only with Workflows write.
const workflowsDir = ".github/workflows/"

// laid is what the commit is written from: the merge's files as they were
// read. A test changes it to make a commit whose tree is not the merge's.
var laid = func(files []vcs.TreeFile) []vcs.TreeFile { return files }

// redactor takes the secrets the command read, and every token a host
// minted for it with the header that carries it, out of what the command
// says from git or a host, and out of every field it prints and records.
type redactor struct {
	secrets run.Secrets
	tokens  []runner.Secret
}

func (r *redactor) hold(s runner.Secret) {
	if s != "" {
		r.tokens = append(r.tokens, s)
	}
}

func (r *redactor) text(s string) string { return run.Printable(r.field(s)) }

// field is s with the secrets and tokens taken out (run.Secrets.RedactWith),
// and nothing else changed where it holds none: a character that draws
// nothing stays in a report's field or a record as it is, kept as the scan
// found it, and is written out only where it is printed (say), never made a
// space. A text that holds a secret broken by such a character comes back
// redacted with every one of them made a space, as text gives it.
func (r *redactor) field(s string) string { return r.secrets.RedactWith(s, r.tokens) }

// report takes rep's every field of text a person or a host could have put
// there through field, once the allow-list has matched its hits as found.
func (r *redactor) report(rep *Report) {
	rep.Line, rep.Remote, rep.Bot = r.field(rep.Line), r.field(rep.Remote), r.field(rep.Bot)
	for _, hits := range [][]scan.Hit{rep.Hits, rep.Passed} {
		for i := range hits {
			hits[i].File, hits[i].Text = r.field(hits[i].File), r.field(hits[i].Text)
		}
	}
	for i := range rep.Problems {
		rep.Problems[i] = r.field(rep.Problems[i])
	}
	for i := range rep.Covered {
		rep.Covered[i].Line, rep.Covered[i].Why = r.field(rep.Covered[i].Line), r.field(rep.Covered[i].Why)
	}
}

func (r *redactor) notMade(err error) error {
	return cli.ExitRedacted(exitNotMade, CodeNotMade, err, r.text)
}

// origin is where git reaches a repository on its host: with a credential
// mint makes before each call, held as a secret, and its header.
func (r *redactor) origin(repo codehost.Repo, mint func(context.Context) (codehost.Credential, error), remote func(codehost.Repo, codehost.Credential) (string, runner.Secret, error)) vcs.Origin {
	return func(ctx context.Context) (vcs.Reach, error) {
		cred, err := mint(ctx)
		if err != nil {
			return vcs.Reach{}, err
		}
		r.hold(cred.Token)
		url, header, err := remote(repo, cred)
		r.hold(header)
		return vcs.Reach{URL: url, Header: header.Reveal(), Minted: cred.Minted}, err
	}
}

// publish is the command: the secrets read first, then the charter opened
// and held to what its file said, then the publication (publishWith).
func (w world) publish(ctx context.Context, out *cli.Output, project string, given flags, dry bool) (*Report, error) {
	// Nothing is started before the one read below; a refusal before it takes
	// every secret's variable out all the same.
	unread := func(err error) (*Report, error) {
		return nil, notMade(errors.Join(err, run.ScrubAccounts(run.EnvNames)))
	}
	if config.InSession() {
		return unread(cli.WithHint("", fmt.Errorf("saasy publish is not run from the Architect's session or any other (%s is set): it pushes to the public repository as the publishing App, whose key no session holds", config.EnvSession), "; ",
			fmt.Sprintf("run it from a terminal, where %s is not set", config.EnvSession)))
	}
	if err := given.check(); err != nil {
		return unread(err)
	}
	p, cfg, err := w.machine()
	if err != nil {
		return unread(err)
	}
	name, proj, err := config.ProjectFor(cfg, project)
	if err != nil {
		return unread(err)
	}
	// The host of the Builder's repository from charter.toml as a file: the
	// charter is opened through git, which must not be started before the
	// read, since it would inherit the keys.
	path := filepath.Join(p.Charter(name), charter.File)
	raw, err := safefs.Read(path, maxCharterFile)
	if err != nil {
		return unread(fmt.Errorf("reading %s, which names the Builder whose repository's host's secret is read: %w", path, err))
	}
	file, err := charter.Parse(raw)
	if err != nil {
		return unread(fmt.Errorf("%s, read as a file: %w", path, err))
	}
	if file.Mirror == (charter.Mirror{}) {
		return unread(cli.WithHint("", fmt.Errorf("the charter of project %s has no [mirror], so it publishes nothing", name), ": ",
			"[mirror] names remote, the public repository on github.com, and builder, the Builder whose repository is published there"))
	}
	privRepo, err := codehost.ParseRemote(file.Builders[file.Mirror.Builder].Remote)
	if err != nil {
		return unread(err)
	}
	hosts := cfg.CodeHosts()
	privHost, err := run.HostIn(hosts, privRepo.Host, "the repository of builder "+file.Mirror.Builder)
	if err != nil {
		return unread(err)
	}
	pubHost, err := run.HostIn(hosts, codehost.GitHubHost, "the public repository "+file.Mirror.Remote)
	if err != nil {
		return unread(err)
	}
	secrets, sources, err := run.PublisherFromEnv(privHost)
	if err != nil {
		return unread(err)
	}
	r := &redactor{secrets: secrets}
	if w.folder != nil {
		if err := w.folder(ctx, p, cfg, &secrets, sources); err != nil {
			return nil, r.notMade(err)
		}
		r.secrets = secrets
	}
	if err := secrets.CheckPublisher(codehost.GitHubHost, pubHost, privRepo.Host, privHost); err != nil {
		return nil, r.notMade(err)
	}

	ch, err := charter.At(p, name, proj).Open(ctx)
	if err != nil {
		return nil, r.notMade(err)
	}
	if warning := ch.Warning(); warning != "" {
		out.Warnf("%s", r.text(warning))
	}
	// The scan and the public side go by the commit: a word added to the file
	// and not committed would be published, and a remote changed there would
	// be published to as the commit names it.
	if keys := differing(file, ch); len(keys) > 0 {
		return nil, r.notMade(cli.WithHint("", fmt.Errorf("the charter of project %s differs in its charter.toml on disk from its commit %s in %s, which saasy publish reads from the commit: nothing more is started", name, short(ch.Commit), strings.Join(keys, ", ")), ". ",
			"Commit the charter, `saasy charter sync`, which checks it, commits it, and pushes it, or put the file back as the commit has it"))
	}
	committed, err := codehost.ParseRemote(ch.Builders[ch.Mirror.Builder].Remote)
	if err != nil || committed.Host != privRepo.Host {
		return nil, r.notMade(cli.WithHint("", fmt.Errorf("the charter of project %s at its commit %s publishes builder %q's repository, on %s, and its charter.toml on disk said builder %q's, on %s, by which the secrets were read: nothing more is started", name, short(ch.Commit), ch.Mirror.Builder, committed.Host, file.Mirror.Builder, privRepo.Host), ". ",
			"`saasy charter sync` commits what the file says, or put the file back as the commit has it"))
	}
	// The studio's exact list the scan matches, from the project's studio
	// folder on this machine as it stands: one that cannot be read publishes
	// nothing, since no scan could be made.
	list, problem := studioindex.ScanList(p.Studio(name))
	if problem != nil {
		return nil, r.notMade(fmt.Errorf("the studio's list of decision IDs and codes the scan matches, in %s, could not be read: %s. Nothing is published", p.Studio(name), problem))
	}
	// Each side's adapter holds its own secret alone.
	priv, err := w.private(committed.Host, privHost, run.Secrets{GitHub: secrets.GitHub, GitHubAppKey: secrets.GitHubAppKey, GitLab: secrets.GitLab})
	if err != nil {
		return nil, r.notMade(err)
	}
	pub, err := w.public(pubHost, run.Secrets{GitHubPublisherKey: secrets.GitHubPublisherKey})
	if err != nil {
		return nil, r.notMade(err)
	}
	svc, err := ticket.NewService(ctx, out, p, proj, ch)
	if err != nil {
		return nil, r.notMade(err)
	}
	defer svc.Index.Close()
	svc.Warn = func(msg string) { out.Warnf("%s", r.text(msg)) }
	svc.Say = func(msg string) { fmt.Fprintln(out.Stderr, out.Color.Dim(r.text(msg))) }
	rep, err := w.publishWith(ctx, out, r, p, ch, list, svc, priv, pub, given, dry)
	if err != nil {
		return nil, r.notMade(err)
	}
	r.report(rep)
	return rep, nil
}

// differing names the keys of charter.toml that saasy publish reads from the
// charter's commit and whose values file, read from disk, holds otherwise:
// the scan's private words, ticket prefix, and switch of the old numbered
// forms, and [mirror]'s two.
func differing(file *charter.Contents, ch *charter.Charter) []string {
	var keys []string
	for key, same := range map[string]bool{
		"private_words":    slices.Equal(file.PrivateWords, ch.PrivateWords),
		"ticket_prefix":    file.TicketPrefix == ch.TicketPrefix,
		"old_id_forms":     file.OldIDForms == ch.OldIDForms,
		"[mirror] remote":  file.Mirror.Remote == ch.Mirror.Remote,
		"[mirror] builder": file.Mirror.Builder == ch.Mirror.Builder,
	} {
		if !same {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// publishWith is the publication, once the secrets are read, the charter is
// open, and the studio's list is read: the merge and its ticket's trailers
// read from the private side, with those of each merge --through covers, its
// line found (lineOf), the public side's copy fetched and held to the
// records, the scan, the commit, its push, and its records.
func (w world) publishWith(ctx context.Context, out *cli.Output, r *redactor, p config.Paths, ch *charter.Charter, list scan.List, svc *ticket.Service, priv gitHost, pub publisher, given flags, dry bool) (*Report, error) {
	project, builder := ch.Project, ch.Builders[ch.Mirror.Builder]
	rep := &Report{Project: project, DryRun: dry, Remote: ch.Mirror.Remote, Covered: []Covered{}, Hits: []scan.Hit{}, Passed: []scan.Hit{}, Problems: []string{}}
	privRepo, err := codehost.ParseRemote(builder.Remote)
	if err != nil {
		return nil, err
	}
	pubRepo, err := codehost.ParseRemote(ch.Mirror.Remote)
	if err != nil {
		return nil, err
	}
	if err := svc.Refresh(ctx); err != nil {
		return nil, err
	}
	say := func(line string) { out.Warnf("%s", r.text(line)) }

	// The private side, under the checkout's lock: its base branch fetched,
	// the merge to publish found, and its tree read whole.
	repoName, err := vcs.RepoName(builder.Remote)
	if err != nil {
		return nil, err
	}
	id, err := run.NewRunID()
	if err != nil {
		return nil, err
	}
	unlock, err := run.CheckoutLock(ctx, p, project, repoName, id, func(who string) {
		say(fmt.Sprintf("waiting for the daemon's checkout of %s, which a run or another saasy publish on this machine is moving (%s)", repoName, who))
	})
	if err != nil {
		return nil, err
	}
	defer unlock()
	private := vcs.BuilderRepo{
		Builder: ch.Mirror.Builder, Remote: builder.Remote, BaseBranch: baseBranch,
		Checkout: p.Checkout(project, repoName), Clone: p.RunClone(project, ch.Mirror.Builder, id),
		Origin:  r.origin(privRepo, func(ctx context.Context) (codehost.Credential, error) { return priv.Credential(ctx, privRepo) }, priv.GitRemote),
		Waiting: say,
	}
	tip, err := private.Base(ctx)
	if err != nil {
		return nil, err
	}
	checkout := vcs.Repo{Dir: private.Checkout}
	history, err := checkout.FirstParents(ctx, tip)
	if err != nil {
		return nil, err
	}
	// The records of the public repository the charter names now, alone: a
	// merge published to another repository is not published to this one.
	// Every record must read all the same, since one that does not could be
	// this repository's last.
	remote := vcs.RepoKey(ch.Mirror.Remote)
	pubs, err := svc.Store.ReadPublications()
	if err != nil {
		return nil, err
	}
	pubs = slices.DeleteFunc(pubs, func(p *ticket.Publication) bool { return p.Remote != remote })
	merge, last, err := next(history, pubs, remote)
	if err != nil {
		return nil, err
	}
	// covered are the merges published, oldest first: the one merge, or with
	// --through every merge up to the one it names, whose tree is published.
	covered := []string{merge}
	if given.through != "" {
		if covered, err = covering(history, merge, given.through, last == nil); err != nil {
			return nil, err
		}
		merge = covered[len(covered)-1]
	}
	if merge == "" {
		rep.Outcome, rep.Merge, rep.Public = Nothing, last.Merge, last.Public
		return rep, nil
	}
	rep.Merge, rep.chained = merge, last != nil
	// stuck is a refusal of what the oldest merge not yet published holds or
	// names, which every later run would meet again, with the way past it.
	// A repository's first publication takes the branch as it stands, which
	// the next merge moves, so its refusal offers none.
	stuck := func(err error) error {
		if given.through != "" || !rep.chained {
			return err
		}
		return cli.WithHint("", err, ". ", throughHint(merge))
	}
	files, tree, err := readTree(ctx, checkout, merge)
	if refused := (*treeRefused)(nil); errors.As(err, &refused) {
		return nil, stuck(err)
	} else if err != nil {
		return nil, err
	}
	trailers, ticketed := map[string][]string{}, ""
	for _, m := range covered {
		if trailers[m], err = checkout.TicketTrailers(ctx, m); err != nil {
			return nil, err
		}
		if ticketed == "" && len(trailers[m]) > 0 {
			ticketed = m
		}
	}
	unlock()
	rep.Files, rep.Tree = len(files), tree
	// again is the command that makes this publication again: under --through
	// the same flag, and the same --line and --kind where the named merge
	// names no ticket, its line theirs.
	again := "saasy publish again"
	if given.through != "" {
		again = "saasy publish --through " + short(merge) + " again"
		if len(trailers[merge]) == 0 {
			again += ", with the same --line and --kind"
		}
	}
	// A merge's ticket is read from the machine's records, which take the
	// Architect's writes at the daemon's tick: a line changed just before the
	// merge, which the daemon has not yet taken, would be published as it was
	// before, and kept there, since the push is never forced. One wait serves
	// every merge published, before any of their tickets is read.
	if ticketed != "" {
		if err := architectTaken(ctx, svc, p.ArchitectRecords(project), ticketed, again); err != nil {
			return nil, err
		}
	}
	if rep.Ticket, rep.Line, rep.Kind, err = lineOf(svc, ch, merge, trailers[merge], given); err != nil {
		if refused := (*lineRefused)(nil); errors.As(err, &refused) && refused.stuck {
			return nil, stuck(err)
		}
		return nil, err
	}
	// The line is printed and recorded through the redactor, and published as
	// it is: one the redactor would change is refused.
	if r.field(rep.Line) != rep.Line {
		return nil, fmt.Errorf("the public line of the merge %s holds what saasy publish takes out of all it prints and records, a secret it holds, a token a host minted for it, or an Anthropic token by its form. Nothing is published", short(merge))
	}
	// The studio's list whole: a decision of the repository's own log named
	// like a studio's is a hit at its path, and on a line naming it as at the
	// gate.
	s, err := scan.New(scan.Forms{Prefix: ch.TicketPrefix, Words: ch.PrivateWords, OldIDForms: ch.OldIDForms, List: list})
	if err != nil {
		return nil, err
	}
	for _, m := range covered[:len(covered)-1] {
		c, err := coveredLine(r, s, svc, ch, m, trailers[m], rep, again)
		if err != nil {
			return nil, err
		}
		rep.Covered = append(rep.Covered, c)
	}
	unrecorded := func(err error) *cli.CodedError {
		then := "the next saasy publish finds the public side holding its tree, and writes the record"
		if len(rep.Covered) > 0 {
			then = fmt.Sprintf("run %s: it finds the public side holding its tree, and writes its record and those of the %d merge(s) it covers", again, len(rep.Covered))
		}
		return cli.WithHint(CodeNotRecorded, fmt.Errorf("%s is published as %s, and its record was not written (%w)", short(merge), short(rep.Public), err), ": ", then)
	}

	// The public side, from its copy alone.
	mirror := vcs.Mirror{
		Dir: p.Mirror(project), Remote: ch.Mirror.Remote, Waiting: say,
		Origin: r.origin(pubRepo, func(ctx context.Context) (codehost.Credential, error) {
			return pub.PublicationCredential(ctx, pubRepo, false)
		}, pub.GitRemote),
	}
	if err := mirror.Ensure(ctx, p.Project(project)); err != nil {
		return nil, err
	}
	head, err := mirror.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	rep.Parent = head
	if head != "" {
		held, err := mirror.TreeOf(ctx, head)
		if err != nil {
			return nil, err
		}
		if held == tree {
			rep.Outcome, rep.Public, rep.Parent = Recorded, head, ""
			if err := w.record(ctx, r, svc, pub, rep); err != nil {
				// The sentence without --json is the cause alone.
				said := unrecorded(err)
				said.Err = err
				return nil, said
			}
			return rep, nil
		}
	}
	if want := lastPublic(last); head != want {
		return nil, cli.WithHint("", fmt.Errorf("the public side's main is at %s, and the last publication to it the records hold left it at %s: someone else changed the public side, or a publication's record is missing", orNone(head), orNone(want)), ". ",
			chiefLooks+": "+ch.Mirror.Remote)
	}

	// No file's bytes or path may hold a secret the command holds, which the
	// scan does not look for and the redactor would take out of the report
	// alone. The path is redacted before it is written out, since a secret
	// broken by a character that draws nothing, written out as its escape, is
	// one the redactor no longer finds.
	heldIn := r.secrets.HeldIn(r.tokens)
	for _, f := range files {
		for _, in := range []struct{ what, text string }{{"the path of", f.Path}, {"the file", string(f.Bytes)}} {
			if held := heldIn(in.text); held != "" {
				return nil, stuck(fmt.Errorf("the merge %s holds %s, which saasy publish holds, in %s %s: nothing is published", short(merge), held, in.what, cli.WrittenOut(r.field(f.Path))))
			}
		}
	}
	scanned(s, files, rep.Line, rep)
	if len(rep.Hits) > 0 || len(rep.Problems) > 0 {
		rep.Outcome = Found
		return rep, nil
	}

	bot, err := pub.AppBot(ctx)
	if err != nil {
		return nil, err
	}
	rep.Bot = bot.Name
	commit, made, err := mirror.Write(ctx, laid(files), head, rep.Line, bot.Name, bot.Email)
	if err != nil {
		return nil, err
	}
	if made != tree {
		return nil, fmt.Errorf("the commit written in the copy, %s, holds the tree %s, and the merge %s holds %s: nothing is pushed", short(commit), short(made), short(merge), short(tree))
	}
	rep.Public = commit
	changed, err := mirror.Changed(ctx, head, commit)
	if err != nil {
		return nil, err
	}
	rep.Workflows = slices.ContainsFunc(changed, func(c vcs.Change) bool { return strings.HasPrefix(c.Path, workflowsDir) })
	if dry {
		rep.Outcome = WouldPublish
		return rep, nil
	}
	mirror.Origin = r.origin(pubRepo, func(ctx context.Context) (codehost.Credential, error) {
		return pub.PublicationCredential(ctx, pubRepo, rep.Workflows)
	}, pub.GitRemote)
	if err := mirror.Push(ctx, commit); err != nil {
		if landed := (*vcs.LandedError)(nil); errors.As(err, &landed) {
			return nil, unrecorded(err)
		}
		return nil, fmt.Errorf("%w; nothing is recorded", err)
	}
	rep.Outcome = Published
	if err := w.record(ctx, r, svc, nil, rep); err != nil {
		return nil, unrecorded(err)
	}
	return rep, nil
}

// throughHint is the way past merge, a merge saasy publish refuses, which it
// would otherwise take again at every run.
func throughHint(merge string) string {
	return fmt.Sprintf("Where a later merge mends what stops %s, saasy publish --through <that merge> publishes that merge's tree over it and the merges between, each recorded", short(merge))
}

// covering is the merges --through publishes, oldest first: of history, the
// base branch's first-parent commits newest first, every one from oldest, the
// oldest not yet published (next), to the one through names by its ID or the
// start of it, whose tree is published over the others. through must name a
// merge after oldest: oldest is published without it, and one before oldest
// would publish an older tree over the newer ones. first is a repository's
// first publication, which takes the branch as it stands, oldest its newest
// merge, so that no merge is after it and --through serves nothing.
func covering(history []string, oldest, through string, first bool) ([]string, error) {
	switch {
	case oldest == "":
		return nil, fmt.Errorf("--through %s names a merge to publish over the merges before it, and every merge of the base branch is published already. Nothing is published", through)
	case first:
		return nil, mended(fmt.Errorf("--through %s names a merge to publish over the merges before it, and this is the public repository's first publication, which takes the base branch as it stands", through), ": ",
			"saasy publish without --through publishes "+short(oldest), nothingPublished)
	}
	var named []int
	for i, commit := range history {
		if strings.HasPrefix(commit, through) {
			named = append(named, i)
		}
	}
	at := slices.Index(history, oldest)
	const later = "--through names a later merge, whose tree is published over the ones before it"
	switch {
	case len(named) == 0:
		return nil, mended(fmt.Errorf("--through %s names no commit of the base branch's first-parent history, the merges saasy publish publishes", through), ": ",
			fmt.Sprintf("it names one after %s, the oldest not yet published", short(oldest)), nothingPublished)
	case len(named) > 1:
		return nil, mended(fmt.Errorf("--through %s names %d commits of the base branch's first-parent history", through, len(named)), ": ", "give more of the merge's ID", nothingPublished)
	case named[0] == at:
		return nil, mended(fmt.Errorf("--through %s names %s, the oldest merge not yet published, which saasy publish publishes without it", through, short(oldest)), ": ", later, nothingPublished)
	case named[0] > at:
		return nil, mended(fmt.Errorf("--through %s names %s, which comes before %s, the oldest merge not yet published", through, short(history[named[0]]), short(oldest)), ": ", later, nothingPublished)
	}
	covered := slices.Clone(history[named[0] : at+1])
	slices.Reverse(covered)
	return covered, nil
}

// coveredLine is a merge --through publishes under the named merge's tree,
// rep's, with its own ticket's line and kind, which its record keeps though
// the commit does not say it, so that the changelog keeps every line; or,
// where its trailer or its ticket is refused (lineOf), with rep's, saying
// why. A line of its own ticket that holds what the redactor takes out or
// what the scan refuses refuses the publication, before anything is started
// on the public side, with the mend, the ticket's line changed and then
// again, the command that publishes: the line is changed, never passed over.
func coveredLine(r *redactor, s *scan.Scanner, svc *ticket.Service, ch *charter.Charter, merge string, trailers []string, rep *Report, again string) (Covered, error) {
	id, line, kind, err := lineOf(svc, ch, merge, trailers, flags{})
	if refused := (*lineRefused)(nil); errors.As(err, &refused) {
		return Covered{Merge: merge, Line: rep.Line, Kind: rep.Kind, Why: refused.why}, nil
	} else if err != nil {
		return Covered{}, err
	}
	at := fmt.Sprintf("the merge %s, which --through %s covers, names ticket %s, whose public line its record would keep", short(merge), short(rep.Merge), id)
	refuse := func(holds string) error {
		return mended(fmt.Errorf("%s, and it holds what %s", at, holds), ": ", fmt.Sprintf("change it, `saasy ticket update %s --public-line \"<sentence>\" --public-kind <kind>`, then run %s", id, again), nothingPublished)
	}
	if r.field(line) != line {
		return Covered{}, refuse("saasy publish takes out of all it prints and records, a secret it holds, a token a host minted for it, or an Anthropic token by its form")
	}
	if hits := s.Published("", []byte(line)); len(hits) > 0 {
		found := make([]string, len(hits))
		for i, h := range hits {
			found[i] = h.Kind + " " + cli.CodeSpan(h.Text)
		}
		return Covered{}, refuse("the scan refuses in published text, " + strings.Join(found, ", "))
	}
	return Covered{Merge: merge, Ticket: id, Line: line, Kind: kind}, nil
}

// architectTaken stops a publication of merge, which names a ticket, while
// the project's Architect records clone at clone holds commits the machine's
// records have not taken (ticket.Service.Untaken), naming their count and
// again, the command that publishes once they are taken: the daemon's next
// tick takes them. A project with no clone, or one level with the machine's
// records, goes on; a clone the take would refuse for its history is said as
// the take says it.
func architectTaken(ctx context.Context, svc *ticket.Service, clone, merge, again string) error {
	n, err := svc.Untaken(ctx, clone)
	var refused *ticket.TakeRefusedError
	switch {
	case errors.As(err, &refused):
		return fmt.Errorf("the merge %s names a ticket, read from the machine's records, and the Architect's records clone holds commits they have not taken, which the take refuses: %w. Nothing is published", short(merge), err)
	case err != nil:
		return fmt.Errorf("the merge %s names a ticket, read from the machine's records, and whether the Architect's records clone holds writes they have not taken could not be told: %w. Nothing is published", short(merge), err)
	case n > 0:
		return cli.WithHint("", fmt.Errorf("the merge %s names a ticket, read from the machine's records, and the Architect's records clone at %s holds %d commit(s) they have not taken, which may change its line: the daemon's next tick takes them, within about a minute while saasy serve runs, or says in its log why it refuses them. Nothing is published", short(merge), clone, n), ": ",
			"once they are taken, run "+again)
	}
	return nil
}

// record writes the publication of rep's merge in the records, of the public
// repository the charter names, and of each merge it covers, in one write,
// rep's merge first (ticket.Service.WritePublications); its bot asked of pub
// where rep has none yet; a dry run writes nothing.
func (w world) record(ctx context.Context, r *redactor, svc *ticket.Service, pub publisher, rep *Report) error {
	if rep.Bot == "" {
		bot, err := pub.AppBot(ctx)
		if err != nil {
			return err
		}
		rep.Bot = bot.Name
	}
	if rep.DryRun {
		return nil
	}
	remote, bot, at := vcs.RepoKey(rep.Remote), r.field(rep.Bot), w.now().UTC()
	pubs := []*ticket.Publication{{Remote: remote, Merge: rep.Merge, Public: rep.Public, Line: r.field(rep.Line), Kind: rep.Kind, Bot: bot, At: at}}
	for _, c := range slices.Backward(rep.Covered) {
		pubs = append(pubs, &ticket.Publication{Remote: remote, Merge: c.Merge, Public: rep.Public, Line: r.field(c.Line), Kind: c.Kind, Bot: bot, At: at})
	}
	return svc.WritePublications(ctx, pubs)
}

// lineRefused is a merge's line refused: why, what was found, and the rest of
// the error, the way on, said after join, and then that nothing is published,
// each where it is said. stuck marks a refusal of what the merge itself
// names, which no later run mends.
type lineRefused struct {
	why string
	lineRest
	stuck bool
}

type lineRest struct{ join, way, nothing string }

func (e *lineRefused) Error() string { return e.why + e.join + e.way + e.nothing }

func (e *lineRefused) Values() cli.ErrorValues {
	return cli.ErrorValues{Message: e.why + e.nothing, Hint: e.way}
}

// lineOf is the merge's public line and its kind, and the ticket they are
// from: the one ticket the merge's ticket trailers name, read from the
// project's records, a task of the project whose Builder's repository is the
// one [mirror] publishes (charter.Charter.Publishes), holding its line; or,
// where the merge names none, --line and --kind, both, and no ticket. Each
// refusal is a lineRefused naming the merge and what was found, before
// anything is started on the public side: two trailers or more, a value that
// is no ticket ID of the project's prefix, a ticket the records lack or whose
// record does not read, another project's, a note, another repository's, a
// ticket with no line, and a flag given for a merge that names a ticket,
// whether the ticket holds a line or not.
func lineOf(svc *ticket.Service, ch *charter.Charter, merge string, trailers []string, given flags) (id, line, kind string, err error) {
	at := "the merge " + short(merge)
	kinds := strings.Join(ticket.PublicKinds, ", ")
	nothing := lineRest{nothing: nothingPublished}
	refuse := func(stuck bool, rest lineRest, why string, args ...any) (string, string, string, error) {
		return "", "", "", &lineRefused{why: fmt.Sprintf(why, args...), lineRest: rest, stuck: stuck}
	}
	switch {
	case len(trailers) == 0 && given.lineSet && given.kindSet:
		return "", given.line, given.kind, nil
	case len(trailers) == 0:
		way := fmt.Sprintf("its public line is given by --line and --kind, both: --line \"<the change, for the public>\" --kind <kind>, one of %s", kinds)
		return refuse(false, lineRest{", so ", way, nothingPublished}, "%s names no ticket, carrying no %s trailer", at, vcs.TicketTrailer)
	case len(trailers) > 1:
		named := make([]string, len(trailers))
		for i, v := range trailers {
			named[i] = cli.CodeSpan(v)
		}
		return refuse(true, nothing, "%s carries %d %s trailers, %s, and a merge names one ticket, whose line it publishes", at, len(trailers), vcs.TicketTrailer, strings.Join(named, ", "))
	}
	id = trailers[0]
	if !ticket.ValidID(id) || !strings.HasPrefix(id, ch.TicketPrefix+"-") {
		return refuse(true, nothing, "%s names %s in its %s trailer, which is no ticket ID of project %s, whose prefix is %s", at, cli.CodeSpan(id), vcs.TicketTrailer, ch.Project, ch.TicketPrefix)
	}
	t, err := svc.Store.ReadTicket(id)
	if err != nil {
		return refuse(true, nothing, "%s names ticket %s, which the records of project %s lack as a ticket that reads: %v", at, id, ch.Project, err)
	}
	mend := fmt.Sprintf("`saasy ticket update %s --public-line \"<sentence>\" --public-kind <kind>`, its kind one of %s, then saasy publish again", id, kinds)
	switch {
	case t.Project != ch.Project:
		return refuse(true, nothing, "%s names ticket %s, which is project %s's, and this publication is project %s's", at, id, t.Project, ch.Project)
	case t.Type != ticket.TypeTask:
		return refuse(true, nothing, "%s names ticket %s, a %s, and a merge's ticket is a task, whose public line its commit carries", at, id, t.Type)
	case !ch.Publishes(t.To):
		return refuse(true, nothing, "%s names ticket %s, for builder %s, whose repository is not the one the charter's [mirror] publishes, builder %s's: it is another repository's ticket", at, id, t.To, ch.Mirror.Builder)
	case given.lineSet || given.kindSet:
		return refuse(false, lineRest{join: ". ", way: "To change the line: " + mend}, "%s names ticket %s, and the public line is the ticket's: --line and --kind serve a merge that names no ticket", at, id)
	case t.PublicLine.Text == "":
		return refuse(false, lineRest{join: ": ", way: mend}, "%s names ticket %s, which has no public line, the commit's message", at, id)
	}
	return id, t.PublicLine.Text, t.PublicLine.Kind, nil
}

// next is the merge to publish of history, the base branch's first-parent
// commits newest first, by pubs, the publications to the public repository
// whose key is remote: the oldest after the newest one a publication names,
// that publication beside it; with none, the newest, since that repository's
// first publication takes the branch as it stands. It is "" where the newest
// is published already.
func next(history []string, pubs []*ticket.Publication, remote string) (string, *ticket.Publication, error) {
	by := map[string]*ticket.Publication{}
	for _, p := range pubs {
		by[p.Merge] = p
	}
	for i, commit := range history {
		if p, ok := by[commit]; ok && i == 0 {
			return "", p, nil
		} else if ok {
			return history[i-1], p, nil
		}
	}
	if len(pubs) > 0 {
		return "", nil, cli.WithHint("", fmt.Errorf("the records hold %d publication(s) to %s, and none names a commit of the base branch's first-parent history: the branch was rewritten, or the records name another repository's merges", len(pubs), remote), ". ", chiefLooks)
	}
	return history[0], nil, nil
}

// treeRefused is a merge's tree refused for what it holds, which every later
// run meets again; any other error of readTree is a failure to read it.
type treeRefused struct{ error }

// readTree reads a merge's tree from the private checkout: every path, mode,
// and file's bytes, a link's target as its bytes, each object held to its ID.
// A submodule is refused, and so are a mode the commit does not keep
// (vcs.Mirror.Write) and a file past maxFile, each a treeRefused, before the
// public side is touched: a publication publishes files alone.
func readTree(ctx context.Context, checkout vcs.Repo, merge string) ([]vcs.TreeFile, string, error) {
	tree, err := checkout.TreeOf(ctx, merge)
	if err != nil {
		return nil, "", err
	}
	entries, err := checkout.TreeAt(ctx, merge)
	if err != nil {
		return nil, "", err
	}
	files := make([]vcs.TreeFile, 0, len(entries))
	for _, e := range entries {
		switch e.Mode {
		case "100644", "100755", "120000":
		case "160000":
			return nil, "", &treeRefused{fmt.Errorf("the merge %s holds a submodule at %s, and a publication publishes files, executables, and links alone: nothing is published", short(merge), cli.WrittenOut(e.Path))}
		default:
			return nil, "", &treeRefused{fmt.Errorf("the merge %s holds %s at the mode %s, and a publication publishes files, executables, and links alone: nothing is published", short(merge), cli.WrittenOut(e.Path), cli.WrittenOut(e.Mode))}
		}
		content, err := checkout.Content(ctx, e, maxFile)
		if tooLarge := (*vcs.TooLargeError)(nil); errors.As(err, &tooLarge) {
			return nil, "", &treeRefused{err}
		} else if err != nil {
			return nil, "", err
		}
		files = append(files, vcs.TreeFile{Path: e.Path, Mode: e.Mode, Bytes: content})
	}
	return files, tree, nil
}

// scanned puts in rep what the scan finds in what would be published: every
// file's bytes and every path (Published), the public line, by the allow-list
// the files hold, which passes a hit by its text in its file and never one of
// the line. A list that cannot be read is a problem, and so is an entry that
// excuses nothing: one in an exact form (scan.Entry.Exact) whose text stands
// at word edges neither in its file's bytes nor in its path, and any other
// whose text is no hit there.
func scanned(s *scan.Scanner, files []vcs.TreeFile, line string, rep *Report) {
	var found []scan.Hit
	var allowed scan.Allowed
	listed := false
	for _, f := range files {
		found = append(found, s.Published(f.Path, f.Bytes)...)
		for _, h := range s.Published(f.Path, []byte(f.Path)) {
			h.Line = 0
			found = append(found, h)
		}
		if f.Path != scan.AllowFile {
			continue
		}
		var err error
		if f.Mode == "120000" {
			err = fmt.Errorf("%s is a link, and the allow-list is a file", scan.AllowFile)
		} else if allowed, err = scan.ParseAllowed(f.Bytes); err == nil {
			listed = true
		}
		if err != nil {
			rep.Problems = append(rep.Problems, err.Error())
		}
	}
	for _, h := range s.Published("", []byte(line)) {
		h.Line = 0
		found = append(found, h)
	}
	for _, h := range found {
		if allowed.Passes(h) {
			rep.Passed = append(rep.Passed, h)
		} else {
			rep.Hits = append(rep.Hits, h)
		}
	}
	for _, e := range allowed.Entries {
		matched := slices.ContainsFunc(found, func(h scan.Hit) bool { return h.File == e.File && h.Text == e.Text })
		if e.Exact() {
			matched = slices.ContainsFunc(files, func(f vcs.TreeFile) bool {
				return f.Path == e.File && (scan.Stands(string(f.Bytes), e.Text) || scan.Stands(f.Path, e.Text))
			})
		}
		if listed && !matched {
			rep.Problems = append(rep.Problems, fmt.Sprintf("the allow-list's entry for %q in %s matches nothing in the merge: an exception that excuses nothing is taken out of the list", e.Text, e.File))
		}
	}
}

func lastPublic(last *ticket.Publication) string {
	if last == nil {
		return ""
	}
	return last.Public
}

func orNone(commit string) string {
	if commit == "" {
		return "no commit"
	}
	return short(commit)
}
