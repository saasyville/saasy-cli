//go:build integration

package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A broker that is stopped while it answers a call lets the call's write
// finish, over a real records repo: the comment is committed, nothing is left
// staged or locked. Were the stop to cancel the call, the write would be made
// to the file and its commit never start.
func TestStoppingTheBrokerLeavesACallsCommitWhole(t *testing.T) {
	testutil.RequireGit(t)
	records := filepath.Join(t.TempDir(), "records")
	if err := vcs.Init(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	svc := &ticket.Service{
		Project: "town", Prefix: "sv", Store: ticket.Store{Dir: records}, Index: ix,
		Repo:  &vcs.Repo{Dir: records, Name: "mayor", Email: "mayor@m1", Held: true},
		Actor: "mayor", Machine: "m1", Builders: []string{"api"},
	}
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	own, err := svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "api's ticket"})
	if err != nil {
		t.Fatal(err)
	}
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := New(Run{Project: "town", Builder: "api", Ticket: own.ID, RunID: testRunID, Token: testToken}, folders, svc)

	// The service asks for the time inside a write, once the records are
	// locked and before the file is written and committed: the test holds the
	// call there.
	entered, release := make(chan struct{}), make(chan struct{})
	first := true
	b.Service.Now = func() time.Time {
		if first {
			first = false
			close(entered)
			<-release
		}
		return time.Now()
	}
	stop, err := b.Start(t.Context())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	c := call(ToolTicketComment, `{"id":"`+own.ID+`","text":"written as the session was stopped"}`)
	if err := b.Folders.WriteCall(c); err != nil {
		t.Fatal(err)
	}
	<-entered

	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned while a call was being answered")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("stop did not return once the call was done")
	}

	a, err := b.Folders.WaitAnswer(c.ID, time.Second)
	if err != nil || a.Error != "" {
		t.Fatalf("the call under way must be answered, not cut short: %+v, %v", a, err)
	}
	if subject := testutil.GitOut(t, records, "log", "-1", "--format=%an|%s"); subject != "builder:api|ticket "+own.ID+": comment" {
		t.Errorf("the comment's commit was made by the broker after the stop, got %q", subject)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the records repo is left with changes not committed:\n%s", status)
	}
	if _, err := os.Lstat(filepath.Join(records, ".git", "index.lock")); err == nil {
		t.Error("git's lock is left behind in the records repo")
	}
	got, err := svc.Store.ReadTicket(own.ID)
	if err != nil || len(got.Comments) != 1 || !strings.Contains(got.Comments[0].Text, "written as the session was stopped") {
		t.Errorf("the comment: %+v, %v", got, err)
	}
}

// The git work's bound, callTimeout, made short here: a call whose commit
// outlasts it is refused, naming what failed, and the next call is answered;
// a call whose push outlasts it is answered as done, its write committed and
// gone out with the next push. The records repository and its remote are the
// test's, and each stall is a program of git's that sleeps past the bound:
// the commit's signing program, and the receive-pack the push starts.
func TestTheGitWorkIsHeldToTheCallsBound(t *testing.T) {
	testutil.RequireGit(t)
	was := callTimeout
	callTimeout = 3 * time.Second
	t.Cleanup(func() { callTimeout = was })
	stall := filepath.Join(t.TempDir(), "stall")
	if err := os.WriteFile(stall, []byte("#!/bin/sh\nexec 2>/dev/null\nexec sleep 20\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	remote := testutil.BareRemote(t)
	records := testutil.CloneOf(t, remote)
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	svc := &ticket.Service{
		Project: "town", Prefix: "sv", Store: ticket.Store{Dir: records}, Index: ix,
		Repo:  &vcs.Repo{Dir: testutil.NoHousekeeping(t, records), Name: "mayor", Email: "mayor@m1"},
		Actor: "mayor", Machine: "m1", Builders: []string{"api"},
	}
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	own, err := svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "api's ticket"})
	if err != nil {
		t.Fatal(err)
	}
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := New(Run{Project: "town", Builder: "api", Ticket: own.ID, RunID: testRunID, Token: testToken}, folders, svc)
	comment := func(text string) Answer {
		t.Helper()
		began := time.Now()
		a := b.Handle(t.Context(), call(ToolTicketComment, `{"id":"`+own.ID+`","text":"`+text+`"}`))
		if took := time.Since(began); took > 15*time.Second {
			t.Errorf("the call %q took %s, past its bound of %s", text, took, callTimeout)
		}
		return a
	}
	texts := func() []string {
		t.Helper()
		got, err := svc.Store.ReadTicket(own.ID)
		if err != nil {
			t.Fatal(err)
		}
		var said []string
		for _, c := range got.Comments {
			said = append(said, c.Text)
		}
		return said
	}

	testutil.Git(t, records, "config", "commit.gpgSign", "true")
	testutil.Git(t, records, "config", "gpg.program", stall)
	refusal(t, comment("held up at its commit"), "git commit")
	testutil.Git(t, records, "config", "--unset", "commit.gpgSign")
	if a := comment("the next call"); a.Error != "" {
		t.Errorf("the call after a commit past the bound: %s", a.Error)
	}
	if said := texts(); strings.Join(said, "|") != "the next call" {
		t.Errorf("the comments after a commit past the bound: %q", said)
	}

	testutil.Git(t, records, "config", "remote.origin.receivepack", stall)
	if a := comment("held up at its push"); a.Error != "" {
		t.Errorf("a call whose push outlasts the bound is answered as done: %s", a.Error)
	}
	late := testutil.GitOut(t, records, "rev-parse", "HEAD")
	if subject := testutil.GitOut(t, records, "log", "-1", "--format=%s"); subject != "ticket "+own.ID+": comment" || testutil.GitOut(t, remote, "rev-parse", "main") == late {
		t.Errorf("the write held up at its push: the records' last commit %q, the remote at it too", subject)
	}
	testutil.Git(t, records, "config", "--unset", "remote.origin.receivepack")
	if a := comment("the push after it"); a.Error != "" {
		t.Errorf("the call after a push past the bound: %s", a.Error)
	}
	if pushed := testutil.GitOut(t, remote, "rev-list", "main"); !strings.Contains(pushed, late) || testutil.GitOut(t, remote, "rev-parse", "main") != testutil.GitOut(t, records, "rev-parse", "HEAD") {
		t.Errorf("the write held up at its push did not go out with the next push")
	}
	if said := texts(); strings.Join(said, "|") != "the next call|held up at its push|the push after it" {
		t.Errorf("the comments: %q", said)
	}
}
