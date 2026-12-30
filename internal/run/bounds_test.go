package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// within reports whether ctx's deadline is d from now, give or take a second.
func within(ctx context.Context, d time.Duration) bool {
	deadline, ok := ctx.Deadline()
	left := time.Until(deadline)
	return ok && left > d-time.Second && left <= d
}

// A declaration or a cap is named first whatever the launcher says, its
// session's own time limit among it, which a gate-again takes up where it
// refuses a declaration and the structured output's cap; an outcome that
// could not be read, in an interrupted run the launcher says was cancelled,
// is an interrupt.
func TestADeclarationOrACapIsNamedFirst(t *testing.T) {
	t.Parallel()
	interrupted, stop := context.WithCancel(t.Context())
	stop()
	for _, end := range []string{runner.EndUntrusted, runner.EndStopped, runner.EndSessionLimit, runner.EndCancelled} {
		if got := sessionEnd(interrupted, runner.RunResult{End: end}, "cannot-complete", nil); got != ticket.SessionDeclared {
			t.Errorf("a declaration with the end %s: %s", end, got)
		}
		if got := sessionEnd(interrupted, runner.RunResult{End: end, Outcome: "error_max_turns"}, "", nil); got != ticket.SessionCap {
			t.Errorf("a cap with the end %s: %s", end, got)
		}
	}
	if got := sessionEnd(interrupted, runner.RunResult{End: runner.EndCancelled}, "", errors.New("unreadable")); got != ticket.SessionInterrupt {
		t.Errorf("an unread outcome in an interrupted run: %s", got)
	}
}

// 500 refused calls are listed whole, and 501 as 500 and a line for the rest.
func TestFiveHundredDenialsAreListed(t *testing.T) {
	t.Parallel()
	for n, want := range map[int]int{500: 500, 501: 501} {
		var rec ticket.RunRecord
		recordSession(&rec, runner.RunResult{Denials: make([]runner.Denial, n), DenialsIn: "the guard's record /r/g"})
		if len(rec.Denials) != want || n == 501 && rec.Denials[500].Tool != "(and 1 more, in the guard's record /r/g)" {
			t.Errorf("%d refused calls: %d listed, the last %+v", n, len(rec.Denials), rec.Denials[len(rec.Denials)-1])
		}
	}
}

// A check's output file of 16 MiB is read, and one a byte longer refused.
func TestACheckOutputOfSixteenMiBIsRead(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	line := strings.Repeat("o", 1023) + "\n"
	for size, read := range map[int]bool{16777216: true, 16777217: false} {
		text := strings.Repeat(line, size/1024) + strings.Repeat("o", size%1024)
		_, err := gateOutput(p, continuedRunID, gateOutputOf(t, p, fmt.Sprint(size), text), roundSecrets().Redact)
		if (err == nil) != read {
			t.Errorf("an output of %d bytes: %v", size, err)
		}
	}
}

// Each text of a round's input is kept whole at its bound and cut at a
// character more, saying so.
func TestEachTextOfARoundsInputIsCutAtItsBound(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	for _, more := range []int{0, 1} {
		rec := continuedRecord(ticket.StatusFailed)
		rec.Failure = &ticket.RunFailure{Stage: StageGate, Reason: strings.Repeat("r", 4000+more)}
		tk := roundTicket()
		tk.Comments[0].Text = strings.Repeat("c", 8000+more)
		gate := must(t)(sourcesOf(tk, rec).Gate(p)).text
		review := must(t)(sourcesOf(roundTicket(), rec).Review(codehost.Review{ID: "2001", Author: "mayor", Verdict: codehost.VerdictChangesRequested, Commit: roundCommit,
			Body: strings.Repeat("v", 20000+more), Comments: []codehost.InlineComment{{Path: "a.go", Line: 3, Body: strings.Repeat("i", 4000+more)}}})).text
		for _, c := range []struct {
			in, of string
			max    int
		}{{gate, "r", 4000}, {gate, "c", 8000}, {review, "v", 20000}, {review, "i", 4000}} {
			kept := fence(3, strings.Repeat(c.of, c.max))
			cut := kept + "\nThat text is cut to its first " + fmt.Sprint(c.max) + " characters."
			if !strings.Contains(c.in, kept) || strings.Contains(c.in, cut) != (more == 1) {
				t.Errorf("a text of %d %q's: cut %v", c.max+more, c.of, strings.Contains(c.in, cut))
			}
		}
	}
}

// The salvage's bound is 5 minutes, a records write's 5 minutes from the
// write whatever became of the run's context, and the write under a bound the
// caller holds, as the move to verifying under the salvage's, has that bound.
func TestARecordsWriteOutlivesAnInterruptForFiveMinutes(t *testing.T) {
	if salvageTimeout != 5*time.Minute || recordTimeout != 5*time.Minute {
		t.Errorf("the salvage's bound %s, a records write's %s", salvageTimeout, recordTimeout)
	}
	interrupted, stop := context.WithCancel(t.Context())
	stop()
	a := &attempt{ctx: interrupted, rec: &ticket.RunRecord{SessionEnd: ticket.SessionServer}}
	salvage, cancel := a.salvage()
	defer cancel()
	var bounds []bool
	transition := func(ctx context.Context, _ string) error {
		bounds = append(bounds, ctx.Err() == nil && within(ctx, 5*time.Minute))
		return nil
	}
	_ = a.write(transition, "")
	shortened, cut := context.WithTimeout(salvage, time.Minute)
	defer cut()
	_ = a.writeIn(shortened, func(ctx context.Context, _ string) error {
		bounds = append(bounds, within(ctx, time.Minute))
		return nil
	}, "")
	if !within(salvage, 5*time.Minute) || salvage.Err() != nil || len(bounds) != 2 || !bounds[0] || !bounds[1] {
		t.Errorf("the salvage's bound and the writes' bounds: %v", bounds)
	}
}

// The note on a pull request no gate judged is bounded at 1 minute.
func TestTheUnjudgedNoteIsBoundedAtAMinute(t *testing.T) {
	t.Parallel()
	host := &pullHost{}
	_, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	d := &Driver{Paths: config.Paths{Root: filepath.Dir(filepath.Dir(j.runDir))}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
	a.rec.SessionEnd, a.rec.Declared = ticket.SessionDeclared, "cannot-complete"
	told := "the Builder declared its ticket failed: cannot-complete"
	if _, err := d.pushedEnd(a, j, told, told, ownWords(ticket.SessionDeclared, "")); err == nil || len(host.said) != 1 || host.within <= 55*time.Second || host.within > time.Minute {
		t.Errorf("said %d times, %s before its bound: %v", len(host.said), host.within, err)
	}
}

// A name is cut at 100 characters, the last message at 600, and a refused
// call's input at 2,000.
func TestTheRecordsTextsAreCutAtTheirBounds(t *testing.T) {
	t.Parallel()
	for _, more := range []int{0, 1} {
		a := &attempt{rec: &ticket.RunRecord{APIError: strings.Repeat("n", 100+more), LastMessage: strings.Repeat("m", 600+more),
			Denials: []ticket.RunDenial{{Tool: "Bash", Input: strings.Repeat("d", 2000+more)}}}}
		a.scrub()
		for got, want := range map[string]string{a.rec.APIError: strings.Repeat("n", 100), a.rec.LastMessage: strings.Repeat("m", 600), a.rec.Denials[0].Input: strings.Repeat("d", 2000)} {
			if more == 1 {
				want += "..."
			}
			if got != want {
				t.Errorf("kept %d characters of a text, want %d", len(got), len(want))
			}
		}
	}
}

// A link at this machine's copy is replaced, its target untouched; the copy is
// read through no link and up to 4 MiB.
func TestThisMachinesCopyIsReadAndWrittenThroughNoLink(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	_, rec := claimedRun(t, p, config.Limits{RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults())
	path, target := filepath.Join(p.Run(boundRun), localRecordFile), filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := kept(p, boundRun); err == nil {
		t.Error("a link at the copy was read")
	}
	(&attempt{dir: p.Run(boundRun), rec: rec}).keep("")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || contents(t, target) != "mine\n" {
		t.Errorf("the link was written through: %v, the target %q", err, contents(t, target))
	}
	for size, refused := range map[int]bool{4194304: false, 4194305: true} {
		if err := os.WriteFile(path, []byte(strings.Repeat(" ", size)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := kept(p, boundRun); err == nil || strings.Contains(err.Error(), "over the 4194304 allowed") != refused {
			t.Errorf("a copy of %d bytes: %v", size, err)
		}
	}
}

func contents(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The sweep's question of a clone is bounded at 30 seconds.
func TestTheSweepsQuestionIsBoundedAtThirtySeconds(t *testing.T) {
	t.Parallel()
	_, _ = asked(t.Context(), func(ctx context.Context) (vcs.Tips, error) {
		if askTimeout != 30*time.Second || !within(ctx, 30*time.Second) {
			t.Errorf("the question's bound is %s", askTimeout)
		}
		return vcs.Tips{}, nil
	})
}

// A run lock is tried 3 times, 100 ms apart; a link at its path refuses it,
// its target untouched; and its line is the run's, its process's, and its
// time's.
func TestARunLockIsTriedThreeTimesAndNeverThroughALink(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	was := lockWait
	t.Cleanup(func() { lockWait = was })
	waits := 0
	lockWait = func() { waits++ }
	for name, lock := range map[string]struct {
		path string
		take func() (func(), error)
	}{
		"the ticket's":    {p.TicketLock("proj", "ex-1234567"), func() (func(), error) { return acquireTicketLock(p, "proj", "ex-1234567", boundRun, false) }},
		"its shadow's":    {p.TicketShadowLock("proj", "ex-1234567"), func() (func(), error) { return acquireTicketLock(p, "proj", "ex-1234567", boundRun, true) }},
		"the run's own":   {p.RunLock("proj", "api", boundRun), func() (func(), error) { return acquireRunLock(p, "proj", "api", boundRun) }},
		"the older run's": {p.BuilderLock("proj", "api"), func() (func(), error) { return acquireRunLock(p, "proj", "api", boundRun) }},
	} {
		held, _, err := takeLock(lock.path, "the lock", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e00", func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		waits = 0
		if _, err := lock.take(); err == nil || waits != 2 || locks.Tries != 3 || locks.Pause != 100*time.Millisecond {
			t.Errorf("%s: %d waits between the tries, %d tries %s apart: %v", name, waits, locks.Tries, locks.Pause, err)
		}
		held.Close()
		target := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(target, []byte("mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(lock.path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, lock.path); err != nil {
			t.Fatal(err)
		}
		if release, err := lock.take(); err == nil || contents(t, target) != "mine\n" {
			if err == nil {
				release()
			}
			t.Errorf("%s, a link: %v; its target %q", name, err, contents(t, target))
		}
		if err := os.Remove(lock.path); err != nil {
			t.Fatal(err)
		}
	}
	if got := LockLine("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e00", 4242, time.Date(2026, 10, 11, 9, 30, 0, 0, time.UTC)); got != "run 0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e00, process 4242, since 2026-10-11T09:30:00Z\n" {
		t.Errorf("the lock's line: %q", got)
	}
}

// The checkout lock waits 15 minutes, looking every 250 ms; refused past its
// wait, the command exits 75.
func TestACheckoutHeldPastTheWaitExitsSeventyFive(t *testing.T) {
	if checkoutWait != 15*time.Minute || checkoutPoll != 250*time.Millisecond {
		t.Errorf("the wait %s, a look every %s", checkoutWait, checkoutPoll)
	}
	wait := checkoutWait
	t.Cleanup(func() { checkoutWait = wait })
	checkoutWait = 300 * time.Millisecond
	p := config.Paths{Root: t.TempDir()}
	release, err := acquireCheckoutLock(t.Context(), p, "proj", "api", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e00", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = acquireCheckoutLock(t.Context(), p, "proj", "api", boundRun, nil)
	var exit *cli.Exit
	if !errors.As(refusal(err), &exit) || exit.Code != 75 {
		t.Errorf("a checkout held past the wait: %v", refusal(err))
	}
}

func busyValues(t *testing.T, err error) cli.ErrorValues {
	t.Helper()
	var exit *cli.Exit
	if !errors.As(refusal(err), &exit) || exit.Code != 75 || exit.Text != "error: "+err.Error() || exit.Values == nil {
		t.Fatalf("not the command's busy refusal: %#v", refusal(err))
	}
	return *exit.Values
}

// The account's hint stands inside its sentence, with the lock's own words
// after it.
func TestARunRefusedForWhatFreesByItselfSaysWhichByItsCode(t *testing.T) {
	wait := checkoutWait
	t.Cleanup(func() { checkoutWait = wait })
	checkoutWait = 10 * time.Millisecond
	p := config.Paths{Root: t.TempDir()}
	release, err := acquireCheckoutLock(t.Context(), p, "proj", "api", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e00", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, held := acquireCheckoutLock(t.Context(), p, "proj", "api", boundRun, nil)
	for _, err := range []error{held, notVerifiedAgain(held, &ticket.RunRecord{RunID: boundRun}, "ex-0000001", "", "", nil)} {
		v := busyValues(t, err)
		if v.Code != "repository-busy" || !strings.Contains(v.Hint, "Start the run again") || !strings.Contains(v.Hint, "clone") || !strings.Contains(v.Message, "being moved by another run") || v.Message+". "+v.Hint != err.Error() {
			t.Errorf("a checkout held: %+v, of %q", v, err)
		}
	}

	account := testutil.ClaudeAccountName
	signIn, err := credentials.LockAccount(p, account)
	if err != nil {
		t.Fatal(err)
	}
	defer signIn()
	d := &Driver{Paths: p, Config: &config.Config{Accounts: config.Accounts{config.ServerAnthropic: {account: {Kind: config.AccountSubscription}}}}}
	_, locked := d.shareAccount("api", config.Builder{Harness: config.VendorClaudeCode, Account: account})
	if !errors.Is(locked, credentials.ErrAccountLocked) {
		t.Fatalf("a run on an account being signed in: %v", locked)
	}
	v := busyValues(t, locked)
	if v.Code != "account-login-changing" || !strings.Contains(v.Hint, "run starts again") || !strings.Contains(v.Message, "being signed in or removed") || strings.Replace(locked.Error(), ": "+v.Hint, "", 1) != v.Message {
		t.Errorf("an account being signed in: %+v, of %q", v, locked)
	}
}

// --unattended makes the run quiet, as --quiet does: its stages are said, and
// no line of the session's or the gate's.
func TestAnUnattendedRunIsQuiet(t *testing.T) {
	t.Parallel()
	if !quietRun(false, true) || !quietRun(true, false) || quietRun(false, false) {
		t.Error("the quiet choice")
	}
	var lines []string
	d := &Driver{Launcher: &followed{actions: []runner.Action{{Tool: "Bash", What: "make"}}}, Quiet: quietRun(false, true), Say: func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }}
	d.follow("/runs/r", "run-1", "/clone", nil)()
	d.say("run %s: a stage", "r")
	if strings.Join(lines, "\n") != "run r: a stage" || d.gateSays() != nil {
		t.Errorf("an unattended run said %q", lines)
	}
}

// The 2,000th action is said; in place of the 2,001st, one line says there
// were more.
func TestTwoThousandActionsAreSaid(t *testing.T) {
	t.Parallel()
	for emitted, said := range map[int]int{2000: 2000, 2001: 2001} {
		var lines []string
		launcher := &followed{actions: make([]runner.Action, emitted-1)}
		for i := range launcher.actions {
			launcher.actions[i] = runner.Action{Tool: "Bash", What: "true"}
		}
		(&Driver{Launcher: launcher, Say: func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }}).follow("/runs/r", "run-1", "/clone", nil)()
		more := strings.Contains(lines[len(lines)-1], "more than 2000 actions")
		if len(lines) != said || more != (emitted == 2001) || !strings.HasPrefix(lines[1999], "  session: Bash: ") {
			t.Errorf("%d actions: %d lines, the last %q", emitted, len(lines), lines[len(lines)-1])
		}
	}
}

// Two resets 60 seconds apart are one, the higher share winning; 61 apart,
// the earlier is passed over.
func TestResetsAMinuteApartAreOne(t *testing.T) {
	t.Parallel()
	reading := func(resets int64, used float64) Reading {
		return Reading{UsageWindow: ticket.UsageWindow{Name: "five_hour", ResetsAt: resets, Used: used}}
	}
	if got := newestReading([]Reading{reading(1000, 0.8), reading(1060, 0.2)}); got.Used != 0.8 {
		t.Errorf("60 seconds apart: %+v", got)
	}
	if got := newestReading([]Reading{reading(1000, 0.8), reading(1061, 0.2)}); got.Used != 0.2 {
		t.Errorf("61 seconds apart: %+v", got)
	}
}

// A reading counts within its window's length, a week where it names none.
func TestAReadingCountsForItsWindowsLength(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 11, 9, 30, 0, 0, time.UTC)
	for minutes, life := range map[int]time.Duration{0: 7 * 24 * time.Hour, 300: 5 * time.Hour} {
		r := Reading{UsageWindow: ticket.UsageWindow{Minutes: minutes}, At: at}
		if !r.Counts(at.Add(life-time.Second)) || r.Counts(at.Add(life)) {
			t.Errorf("a window of %d minutes counts for other than %s", minutes, life)
		}
	}
}
