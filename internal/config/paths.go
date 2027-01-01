package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// EnvHome overrides the config root. Tests and scratch runs set it; normal
// use leaves it unset and gets ~/.saasy.
const EnvHome = "SAASY_HOME"

const defaultDirName = ".saasy"

const (
	// lockSuffix ends the name of every lock in Locks and in RunPlaces.
	lockSuffix = ".lock"
	// ticketLocksDir is the folder of Locks that holds the tickets' locks.
	ticketLocksDir = "tickets"
	runPlacesDir   = "run-places"
	// placesCount is the name, before lockSuffix, of the lock of RunPlaces that
	// is no place, and of the one of CILanes that is no lane.
	placesCount = "count"
	// ciEvery is the name, before lockSuffix, of the one other lock of CILanes
	// that is no lane.
	ciEvery    = "every"
	ciLanesDir = "ci-lanes"
	ciQueueDir = "queue"
)

// RootOverride is set by the global --root flag and wins over $SAASY_HOME.
// It exists so scratch runs need no environment prefix on the command line.
var RootOverride string

// Root returns the config root: --root, then $SAASY_HOME, otherwise ~/.saasy.
// Every other path saasy touches derives from this one value; Paths builds
// them.
func Root() (string, error) {
	if RootOverride != "" {
		abs, err := filepath.Abs(RootOverride)
		if err != nil {
			return "", fmt.Errorf("--root %q is not a usable path: %w", RootOverride, err)
		}
		return abs, nil
	}
	if v := os.Getenv(EnvHome); v != "" {
		abs, err := filepath.Abs(v)
		if err != nil {
			return "", fmt.Errorf("%s=%q is not a usable path: %w", EnvHome, v, err)
		}
		return abs, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot locate the home directory for ~/%s: %w (set %s to choose a root explicitly)", defaultDirName, err, EnvHome)
	}
	return filepath.Join(home, defaultDirName), nil
}

// Paths derives every on-disk location from the root. Nothing else in the
// codebase may build a path under the root by hand. Locations are fixed:
// there are no per-user overrides for where a project's repos live.
type Paths struct {
	Root string
}

// ConfigDir is the folder the machine's config is in, a folder of its own: a
// session is given folders and never a single file, and the Architect's floor
// closes the folder whole.
func (p Paths) ConfigDir() string { return filepath.Join(p.Root, "config") }

// Config is the single config file, in its own folder: where every write
// goes (Save), and where a read finds it once it has moved (Locate).
func (p Paths) Config() string { return filepath.Join(p.ConfigDir(), "config.toml") }

// OldConfig is where the config file was before it had a folder of its own:
// read while only it holds the file, and moved from by `saasy serve` and
// `saasy charter sync` alone (Move).
func (p Paths) OldConfig() string { return filepath.Join(p.Root, "config.toml") }

// Skills is where `saasy init` installed the built-in skills before the
// charter retired the folder. Nothing reads it; Retired names it while it is
// there.
func (p Paths) Skills() string { return filepath.Join(p.Root, "skills") }

// The roles, each also the folder its skills are filed under, at each tier;
// the skills every role gets are under SkillsShared, in the studio's layout
// (studio.go).
const (
	RoleArchitect = "architect"
	RoleBuilder   = "builder"
	RoleInspector = "inspector"
)

// RoleChief is the human's role name.
const RoleChief = "chief"

// OldRoleChief is RoleChief's old name. A record written before the rename
// may hold it, and is read as RoleChief, never rewritten; where a person or a
// Builder types it, it is refused, naming RoleChief.
const OldRoleChief = "mayor"

// ReservedNames are the role names no Builder may be registered under: a
// ticket addressed to one of them is addressed to the role. The Chief's old
// name stays reserved, since old records hold it.
var ReservedNames = []string{RoleArchitect, RoleChief, OldRoleChief, RoleInspector}

// NoteAddressees are the roles a note may be addressed to besides a
// registered Builder. The Inspector joins when it exists; until then a note
// to it would sit unread, so it is refused rather than filed.
var NoteAddressees = []string{RoleArchitect, RoleChief}

// ActorSaasy is the author of what the run command itself writes: the status
// transitions of a run, its run record, the notes to consumers. They are
// neither the Chief's word nor a Builder's.
const ActorSaasy = "saasy"

// Reserved reports whether name is a role name or saasy's own, which no
// Builder may be registered under.
func Reserved(name string) bool { return name == ActorSaasy || contains(ReservedNames, name) }

// StudioSkills holds the project's own skills, in its studio.
func (p Paths) StudioSkills(project string) string {
	return filepath.Join(p.Studio(project), StudioSkillsDir)
}

// skillsHanded is each role whose sessions are handed skills, with the
// folders they are filed under, at each tier. It is the one place that says
// so: a role it leaves out is handed none, so that no role's sessions can come
// to read a folder the studio's sync does not check.
var skillsHanded = []struct {
	role    string
	folders []string
}{
	{RoleArchitect, []string{RoleArchitect, SkillsShared}},
	{RoleBuilder, []string{RoleBuilder, SkillsShared}},
}

// SkillFolders are the folders of skills, each by its name in a skills folder,
// that a session of role is handed: its own role's and the shared one.
func SkillFolders(role string) []string {
	for _, h := range skillsHanded {
		if h.role == role {
			return slices.Clone(h.folders)
		}
	}
	return nil
}

// SkillRoles are the roles whose sessions are handed folder, one of the
// folders of skills by its name.
func SkillRoles(folder string) []string {
	var roles []string
	for _, h := range skillsHanded {
		if slices.Contains(h.folders, folder) {
			roles = append(roles, h.role)
		}
	}
	return roles
}

// HandedSkillFolders are the folders of skills that some role's sessions are
// handed, sorted, each once.
func HandedSkillFolders() []string {
	var folders []string
	for _, h := range skillsHanded {
		folders = append(folders, h.folders...)
	}
	slices.Sort(folders)
	return slices.Compact(folders)
}

// SkillDirs are the folders a session of the given role is handed
// (SkillFolders), the built-in ones first and then the project's. builtin is
// the folder the built-in skills were written into from the binary for this
// session (templates.WriteSkills); nothing under the config root is read for
// them. A folder that does not exist holds no skills.
func (p Paths) SkillDirs(builtin, project, role string) []string {
	return append(foldersIn(builtin, SkillFolders(role)), p.StudioSkillDirs(project, role)...)
}

// StudioSkillDirs are the folders of SkillDirs that hold the project's own
// skills.
func (p Paths) StudioSkillDirs(project, role string) []string {
	return foldersIn(p.StudioSkills(project), SkillFolders(role))
}

// foldersIn is each of names as a path in dir.
func foldersIn(dir string, names []string) []string {
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = filepath.Join(dir, name)
	}
	return paths
}

// WorkspaceSkillsDir is where, inside a workspace, the Architect's skills
// are installed: the vendor's project skills folder, which loads only in
// sessions started there.
var WorkspaceSkillsDir = filepath.Join(".claude", "skills")

// WorkspaceSkills is WorkspaceSkillsDir in the project's workspace.
func (p Paths) WorkspaceSkills(project string) string {
	return filepath.Join(p.Workspace(project), WorkspaceSkillsDir)
}

// StudioSubagents holds the project's subagents, in its studio.
func (p Paths) StudioSubagents(project string) string {
	return filepath.Join(p.Studio(project), StudioSubagentsDir)
}

// WorkspaceAgentsDir is where, inside a workspace, the Architect's subagents
// are installed: the vendor's project agents folder, which loads only in
// sessions started there.
var WorkspaceAgentsDir = filepath.Join(".claude", "agents")

// WorkspaceAgents is WorkspaceAgentsDir in the project's workspace.
func (p Paths) WorkspaceAgents(project string) string {
	return filepath.Join(p.Workspace(project), WorkspaceAgentsDir)
}

// Templates is where `saasy init` installed editable copies of the embedded
// templates before the charter retired the folder: a project's own versions
// live in its charter now. Nothing reads it; Retired names it while it is
// there.
func (p Paths) Templates() string { return filepath.Join(p.Root, "templates") }

// Retired lists the folders under the root that saasy once wrote editable
// copies into and no longer creates or reads, of those that exist. saasy
// never removes them: what they hold is the Chief's to look at and remove.
func (p Paths) Retired() []string {
	var there []string
	for _, dir := range []string{p.Templates(), p.Skills()} {
		if _, err := os.Lstat(dir); err == nil {
			there = append(there, dir)
		}
	}
	return there
}

// RetiredNotice is the line a command says of a folder Retired names.
func RetiredNotice(dir string) string {
	return dir + " is there, and saasy no longer reads it: a project's own templates live in its charter, under templates/, and its skills in its studio. Look at what it holds, then remove it"
}

// Index is the rebuildable SQLite index over every project's records.
func (p Paths) Index() string { return filepath.Join(p.Root, "index.db") }

// IndexFiles are the index and the files SQLite keeps beside it while it
// is open (the write-ahead log, its shared memory, a rollback journal): what
// a floor closes to close the index.
func (p Paths) IndexFiles() []string {
	index := p.Index()
	return []string{index, index + "-wal", index + "-shm", index + "-journal"}
}

// RecordsLock is the lock a saasy process holds for one write to the
// project's records (ticket.Service.lock): beside the records folder.
func (p Paths) RecordsLock(project string) string { return p.Records(project) + ".lock" }

// Projects is the parent of every per-project directory.
func (p Paths) Projects() string { return filepath.Join(p.Root, "projects") }

// Project is one project's directory: its records, studio, workspace, builder
// clones, and daemon checkouts all live under it.
func (p Paths) Project(project string) string { return filepath.Join(p.Projects(), project) }

// Records is the project's records repo clone.
func (p Paths) Records(project string) string { return filepath.Join(p.Project(project), "records") }

// Tickets is the ticket file directory inside the project's records.
func (p Paths) Tickets(project string) string { return filepath.Join(p.Records(project), "tickets") }

// RunRecords is the run record directory inside the project's records.
func (p Paths) RunRecords(project string) string { return filepath.Join(p.Records(project), "runs") }

// ServeLock is the project's serve lock on this machine: one daemon of a
// project per machine, held on the open file as the run locks are, holding
// the daemon's process ID. Which machine serves the project is the lease ref
// at the records remote, not a file.
func (p Paths) ServeLock(project string) string {
	return filepath.Join(p.Project(project), "serve.lock")
}

// CharterLock is the lock a command holds while it brings the project's
// charter clone up to date with its origin and reads it: the daemon and the
// runs it starts each do that in the one clone, and two moves of it at once
// fail on git's own ref lock.
func (p Paths) CharterLock(project string) string {
	return filepath.Join(p.Project(project), "charter.lock")
}

// Architect is the folder of what the project's Architect session writes on
// this machine that is not the workspace: its records clone and the index
// over it.
func (p Paths) Architect(project string) string {
	return filepath.Join(p.Project(project), "architect")
}

// ArchitectRecords is the records clone the Architect's session writes:
// cloned from this machine's records folder with no hard links, its one
// remote that folder, never pushed. The daemon takes its commits by fetching
// from it, and the records folder itself is closed to the session by the
// floor.
func (p Paths) ArchitectRecords(project string) string {
	return filepath.Join(p.Architect(project), "records")
}

// ArchitectIndex is the session's own index over its clone, apart from the
// machine's, so that the session's process writes nothing the daemon reads.
func (p Paths) ArchitectIndex(project string) string {
	return filepath.Join(p.Architect(project), "index.db")
}

// EnvSession names the role of the session a command is started from. The
// Architect's settings set it to SessionArchitect through the vendor's env
// key, and a ticket command started with it works in the session's records
// clone; without it, in the machine's records. A command that is the
// person's alone, from a terminal, is refused with it set to any value but
// the empty one (InSession).
const EnvSession = "SAASY_SESSION"

// SessionArchitect is EnvSession's value in the Architect's session.
const SessionArchitect = RoleArchitect

// ArchitectSession reports whether this process was started from the
// Architect's session, EnvSession holding SessionArchitect exactly. It
// chooses where a command works and what it says: a ticket command's records
// clone, the session's own, with the refusals that follow from that choice
// (the clone missing, and an approval, which the take refuses from the
// clone), and the lines of serve status and charter status that say what
// they do not look at. Locate refuses the config's old place to that session
// alone. It refuses no command that is the person's alone: InSession does.
func ArchitectSession() bool { return os.Getenv(EnvSession) == SessionArchitect }

// InSession reports whether this process was started from a session of any
// role, EnvSession set to any value but the empty one, the Architect's or
// another: a command that is the person's alone refuses it, since only a
// marker unset or empty says a terminal.
func InSession() bool { return os.Getenv(EnvSession) != "" }

// Studio is the project's studio repo clone: blueprints, workspace files,
// project skills, scripts.
func (p Paths) Studio(project string) string { return filepath.Join(p.Project(project), "studio") }

// Charter is the project's charter clone: who its Builders are and what they
// may do. Only the Chief writes it, and saasy reads it from its commit, never
// from the files in this folder.
func (p Paths) Charter(project string) string { return filepath.Join(p.Project(project), "charter") }

// Blueprints is the shared knowledge inside the studio: architecture,
// decisions, plans, specs.
func (p Paths) Blueprints(project string) string {
	return filepath.Join(p.Studio(project), StudioBlueprintsDir)
}

// Workspace is the fixed directory the architect session runs in: the
// rendered CLAUDE.md, .claude/, and a relative link to the studio. A human
// who wants it visible links to it from wherever they like.
func (p Paths) Workspace(project string) string {
	return filepath.Join(p.Project(project), "workspace")
}

// WorkspaceStudioLink is the symlink inside the workspace that points at
// the studio; its target is relative so the project directory can move.
func (p Paths) WorkspaceStudioLink(project string) string {
	return filepath.Join(p.Workspace(project), "studio")
}

// WorkspaceStudioTarget is what WorkspaceStudioLink points to.
const WorkspaceStudioTarget = "../studio"

// Builders is the parent of the project's builder clones.
func (p Paths) Builders(project string) string { return filepath.Join(p.Project(project), "builders") }

// BuilderClones is the folder that holds the clones of one builder's runs,
// and nothing else.
func (p Paths) BuilderClones(project, builder string) string {
	return filepath.Join(p.Builders(project), builder)
}

// RunClone is the full clone a builder works in for one run: a path that
// holds the run's ID, which no later run uses.
func (p Paths) RunClone(project, builder, runID string) string {
	return filepath.Join(p.BuilderClones(project, builder), runID)
}

// Locks is the parent of the project's locks. A run holds two of them to its
// end: its ticket's, or its ticket's shadow's, and its own.
func (p Paths) Locks(project string) string { return filepath.Join(p.Project(project), "locks") }

// TicketLock is held by a real run of the ticket, a gate-again among them,
// and TicketShadowLock by a run of its shadow, so that one of each goes at a
// time on this machine, whichever Builder it is of. Neither file is ever
// removed: a run that had opened it would hold a lock that no other run finds.
func (p Paths) TicketLock(project, ticket string) string {
	return filepath.Join(p.Locks(project), ticketLocksDir, ticket+lockSuffix)
}

func (p Paths) TicketShadowLock(project, ticket string) string {
	return filepath.Join(p.Locks(project), ticketLocksDir, ticket+".shadow"+lockSuffix)
}

// RunLock is one run's own lock, by which every other process on this machine
// tells that the run goes and whose Builder's it is. It is removed once the
// run has ended.
func (p Paths) RunLock(project, builder, runID string) string {
	return filepath.Join(p.Locks(project), builder+"."+runID+lockSuffix)
}

// BuilderLock is the one lock that a run of an older saasy holds. No run of
// this saasy takes it.
func (p Paths) BuilderLock(project, builder string) string {
	return filepath.Join(p.Locks(project), builder+lockSuffix)
}

// LockOfRun reads the name of a file in Locks as a run's lock: its Builder and
// its run, runID "" where the name holds a Builder's alone (BuilderLock). ok
// is false for the name of no run's lock.
func LockOfRun(name string) (builder, runID string, ok bool) {
	name, ok = strings.CutSuffix(name, lockSuffix)
	builder, runID, _ = strings.Cut(name, ".")
	return builder, runID, ok && builder != ""
}

// CheckoutLock is the lock of the daemon's checkout of a repository on this
// machine, repo the checkout's folder name (Checkout): a run holds it while
// it moves the checkout, from the base's fetch until its clone is made, so
// that two runs on one repository never move it at once. In a folder of its
// own beside the runs' own locks, so that no repository's name can be read as
// a run's.
func (p Paths) CheckoutLock(project, repo string) string {
	return filepath.Join(p.Locks(project), "checkouts", repo+lockSuffix)
}

// Holds is the project's daemon's word on its holds in force on this
// machine, per server and per account, which `saasy serve status` prints, and
// on its after-hours work, which `saasy after-hours status` prints too; the
// daemon writes it and never reads it, all of it being its memory alone.
func (p Paths) Holds(project string) string { return filepath.Join(p.Project(project), "holds.json") }

// Paused is the parent of the project's pause flags, and Pause the flag file
// of one Builder: while it is there, no run of that Builder starts. It is a
// fact of this machine, like the clones beside it.
func (p Paths) Paused(project string) string { return filepath.Join(p.Project(project), "paused") }

func (p Paths) Pause(project, builder string) string {
	return filepath.Join(p.Paused(project), builder+".json")
}

// Cache is the project's own dependency cache: what the prefetch downloads
// and the project's builders read, and no other project's. A preset names a
// folder under it with the {cache} placeholder.
func (p Paths) Cache(project string) string { return filepath.Join(p.Project(project), "cache") }

// Checkouts is the parent of the daemon's own checkouts for the project.
func (p Paths) Checkouts(project string) string {
	return filepath.Join(p.Project(project), "checkouts")
}

// Checkout is the daemon's own checkout of a repo, never the builder's clone.
func (p Paths) Checkout(project, repo string) string {
	return filepath.Join(p.Checkouts(project), repo)
}

// Mirror is the folder of the project's copy of its public repository, in
// which a publication writes its commit from the private repository's files
// and pushes it from (vcs.Mirror): beside the checkouts and the Builders'
// clones and never under either, so that nothing that fetches from the
// private repository ever shares its git with the public copy, and closed to
// every session as they are.
func (p Paths) Mirror(project string) string { return filepath.Join(p.Project(project), "mirror") }

// Pulls is the parent of what a run leaves for the reads of its pull request,
// one folder per ticket named by its ID (PullsOf), and of ShadowPulls, and
// nothing else at its top: the Architect's session is handed it to read
// alone, and the harness takes up a .claude folder at the top of a folder it
// is handed.
func (p Paths) Pulls(project string) string { return filepath.Join(p.Project(project), "pulls") }

// PullsOf is one ticket's folder under Pulls: a copy of each verified commit
// its runs brought to review, in a folder named by the commit, and the
// ticket's history beside them (vcs.BuilderRepo.ForReads).
func (p Paths) PullsOf(project, ticket string) string {
	return filepath.Join(p.Pulls(project), ticket)
}

// ShadowPulls is the folder under Pulls of what shadows leave for their
// grades, one folder per shadowed ticket named by its ID (ShadowPullsOf), and
// nothing else at its top.
func (p Paths) ShadowPulls(project string) string {
	return filepath.Join(p.Pulls(project), vcs.ShadowsDir)
}

// ShadowPullsOf is one ticket's folder under ShadowPulls: the copy of the
// verified commit of its shadow that ended done, with the pull request it
// would have opened, and its history beside it, apart from the ticket's own
// folder, which the reads of the real pull request read.
func (p Paths) ShadowPullsOf(project, ticket string) string {
	return filepath.Join(p.ShadowPulls(project), ticket)
}

// FailToPass holds what the fail-to-pass check keeps. Each merged ticket has
// its own verdict file (FailToPassVerdict) and tries, and beside them are the
// machine tests, the file of the nights (FailToPassNights), and a person's
// request to begin the work now (AfterHoursRequest). The first write makes the
// folder.
func (p Paths) FailToPass(project string) string {
	return filepath.Join(p.Project(project), "fail-to-pass")
}

// FailToPassVerdict is one ticket's verdict's file under FailToPass.
func (p Paths) FailToPassVerdict(project, ticket string) string {
	return filepath.Join(p.FailToPass(project), ticket+".json")
}

// FailToPassTries is the folder of one ticket's tries under FailToPass, each try
// in a folder of its own named by its ID (FailToPassTry), which is the run
// directory its commands' stages are made in.
func (p Paths) FailToPassTries(project, ticket string) string {
	return filepath.Join(p.FailToPass(project), "tries", ticket)
}

func (p Paths) FailToPassTry(project, ticket, try string) string {
	return filepath.Join(p.FailToPassTries(project, ticket), try)
}

// FailToPassMachineTests is the folder of the machine tests of one group of
// tickets under FailToPass, each in a folder of its own named by its ID
// (FailToPassMachineTest): apart from the tickets' tries, so that no try
// removes it.
func (p Paths) FailToPassMachineTests(project, group string) string {
	return filepath.Join(p.FailToPass(project), "machine", group)
}

func (p Paths) FailToPassMachineTest(project, group, test string) string {
	return filepath.Join(p.FailToPassMachineTests(project, group), test)
}

// FailToPassNights holds the work in progress, the night's machine tests and
// the count of nights. Its name cannot collide with a verdict's file because
// every ticket ID contains a dash.
func (p Paths) FailToPassNights(project string) string {
	return filepath.Join(p.FailToPass(project), "nights.json")
}

// AfterHoursRequest is a person's request that the project's daemon begin the
// night's after-hours work now. It is in the check's folder because that is
// closed to the Architect's session already, and it has no dash in its name, so
// that it is no verdict's file.
func (p Paths) AfterHoursRequest(project string) string {
	return filepath.Join(p.FailToPass(project), "requested.json")
}

// FailToPassLock is the machine's one lock of the fail-to-pass check, the same
// for every project: while a call works on the check, no other does on this
// machine. It is held on the open file, which is never replaced or removed,
// since a new file at this path would be a second lock.
func (p Paths) FailToPassLock() string { return filepath.Join(p.Root, "fail-to-pass.lock") }

// RunPlaces is the folder of the machine's places, the same for every project:
// a lock file for each run that may go at once (RunPlace), and the lock under
// which they are counted and taken (RunPlacesLock). It is made by the first
// run or daemon that takes or counts them, and by no command that only shows
// them. No lock of a place or of their count is ever removed, since a new file
// at a held one's path would be a second lock. CILanes stands in it too.
func (p Paths) RunPlaces() string { return filepath.Join(p.Root, runPlacesDir) }

// RunPlace is the lock file of the machine's place number n, from 1. A run
// holds it to its process's end, and its line says whose run that is.
func (p Paths) RunPlace(n int) string {
	return filepath.Join(p.RunPlaces(), strconv.Itoa(n)+lockSuffix)
}

// PlaceNumber is the place that a file of RunPlaces, by its name, is the lock
// of.
func PlaceNumber(name string) (n int, ok bool) {
	number, isLock := strings.CutSuffix(name, lockSuffix)
	n, err := strconv.Atoi(number)
	return n, isLock && err == nil && n > 0 && strconv.Itoa(n) == number
}

// RunPlacesLock is held for as long as a count of the places, or the taking of
// one, takes: two processes never count them at once.
func (p Paths) RunPlacesLock() string { return filepath.Join(p.RunPlaces(), placesCount+lockSuffix) }

// CILanes is the folder of the machine's CI lanes, the same for every project:
// a lock file for each gate that may run its commands at once (CILane), one that
// stands for all of them together (CIEveryLane), the lock under which they are
// counted and taken (CILanesLock), and the queue for them (CIQueue). It stands
// inside RunPlaces, so that what closes that folder to a session closes this one.
// Of its files the queue's alone are ever removed.
func (p Paths) CILanes() string { return filepath.Join(p.RunPlaces(), ciLanesDir) }

// CILane is the lock file of the machine's CI lane number n, from 1.
func (p Paths) CILane(n int) string { return filepath.Join(p.CILanes(), strconv.Itoa(n)+lockSuffix) }

// CIEveryLane is the lock file of all the machine's CI lanes at once: while it is
// held no lane is free, however many the config gives the machine.
func (p Paths) CIEveryLane() string { return filepath.Join(p.CILanes(), ciEvery+lockSuffix) }

// CILanesLock is held for as long as a look at the CI lanes and their queue
// takes, with what is taken, made, or removed at it.
func (p Paths) CILanesLock() string { return filepath.Join(p.CILanes(), placesCount+lockSuffix) }

// CIQueue is the folder of the gates that wait for a CI lane, a lock file for
// each (CIQueueEntry).
func (p Paths) CIQueue() string { return filepath.Join(p.CILanes(), ciQueueDir) }

// CIQueueEntry is the lock file of the gate that waits for a CI lane with
// number n, from 1, among those of rank. The name alone says both, so that no
// line in a file decides whose turn it is.
func (p Paths) CIQueueEntry(rank, n int) string {
	return filepath.Join(p.CIQueue(), strconv.Itoa(rank)+"-"+strconv.Itoa(n)+lockSuffix)
}

// CIQueueNumbers is the rank and the number that a file of CIQueue, by its
// name, is the entry of.
func CIQueueNumbers(name string) (rank, n int, ok bool) {
	first, rest, _ := strings.Cut(name, "-")
	rank, isRank := PlaceNumber(first + lockSuffix)
	n, isNumber := PlaceNumber(rest)
	return rank, n, isRank && isNumber
}

// AfterHoursPause is the machine's one pause flag for the work saasy does
// after hours, the same for every project: while it is there, none of that work
// starts. A person sets and lifts it from a terminal, and it is closed to the
// Architect's session.
func (p Paths) AfterHoursPause() string { return filepath.Join(p.Root, "after-hours-paused.json") }

// Runs is the parent of per-run working directories (settings, transcripts,
// gate output).
func (p Paths) Runs() string { return filepath.Join(p.Root, "runs") }

// Tools holds the pinned tools saasy keeps a copy of.
func (p Paths) Tools() string { return filepath.Join(p.Root, "tools") }

// BrokerSockets is the folder of the Codex runs' brokers' sockets: short, so
// that a socket's path stays under the limit a Unix socket's name has, and
// closed to every session.
func (p Paths) BrokerSockets() string { return filepath.Join(p.Root, "b") }

// PinnedClaude is saasy's own copy of one version of the vendor CLI: a folder
// per version with the one file in it, so that opening the folder to a
// session opens nothing else.
func (p Paths) PinnedClaude(version string) string {
	return filepath.Join(p.Tools(), "claude", version, "claude")
}

// CodexPackageDir is the folder, in a Codex version's folder under Tools,
// that holds saasy's copy of the cask's whole package: code mode's host and
// the bundled tools are found by the package's layout.
const CodexPackageDir = "package"

// PinnedCodex is the Codex a run starts, its package copy's bin/codex.
func (p Paths) PinnedCodex(version string) string {
	return filepath.Join(p.Tools(), "codex", version, CodexPackageDir, "bin", "codex")
}

// Credentials is the machine's credentials folder when its config names no
// other: made only when something is stored in it, and closed to every
// session.
func (p Paths) Credentials() string { return filepath.Join(p.Root, "credentials") }

// Logins is the parent of the logins saasy keeps outside the credentials
// folder, whose walk refuses the modes Claude Code writes, each tool's in a
// folder of its own name: closed to every session whole, but for the names a
// Builder's boundary opens in its own account's folder.
func (p Paths) Logins() string { return filepath.Join(p.Root, "logins") }

// ClaudeTool is the folder of Logins that holds the subscription accounts'
// folders, named for the tool, so that another tool's logins may go beside
// them.
const ClaudeTool = "claude"

// ClaudeLogins is the parent of the subscription accounts' folders and of
// the files beside each.
func (p Paths) ClaudeLogins() string { return filepath.Join(p.Logins(), ClaudeTool) }

// Login is the folder of the subscription account named account: Claude
// Code's config folder for that account's Builders, made by `saasy login
// claude` where it is not there, whose sign-in through Claude Code keeps its
// login in it. saasy never reads the login; a launch makes only the folders
// that hold each session's history in it, where they are not there.
func (p Paths) Login(account string) string { return filepath.Join(p.ClaudeLogins(), account) }

// SignedIn is the file beside the subscription account's folder that holds
// when `saasy login claude` last saw a sign-in into it finish, and nothing
// else: closed to every session, as the folder is.
func (p Paths) SignedIn(account string) string {
	return filepath.Join(p.ClaudeLogins(), account+SignedInSuffix)
}

// SignedOut is the file beside the subscription account's folder that holds
// when `saasy login claude` signed the folder's login out with no sign-in
// recorded after it, and nothing else.
func (p Paths) SignedOut(account string) string {
	return filepath.Join(p.ClaudeLogins(), account+SignedOutSuffix)
}

// LoginLock is the subscription account's lock, beside its folder and never
// in it: shared by every run on the account until its session has ended and
// its history has left the folder, and held alone by `saasy login claude`
// and its --remove while they go. Its name is not <account>.lock, the path
// Claude Code tries for a lock of its own beside its config folder.
func (p Paths) LoginLock(account string) string {
	return filepath.Join(p.ClaudeLogins(), account+LoginLockSuffix)
}

// The endings of the names of the files beside a subscription account's
// folder: its sign-in time, its sign-out time, and its lock.
const (
	SignedInSuffix  = ".signed-in"
	SignedOutSuffix = ".signed-out"
	LoginLockSuffix = ".saasy-lock"
)

// Run is one run's working directory.
func (p Paths) Run(runID string) string { return filepath.Join(p.Runs(), runID) }

// DaemonSocket is the local API socket.
func (p Paths) DaemonSocket() string { return filepath.Join(p.Root, "daemon.sock") }

// DaemonLog is the JSON log file.
func (p Paths) DaemonLog() string { return filepath.Join(p.Root, "daemon.log") }

// layoutDirs are the directories init creates, the config's own folder
// among them. Project directories are created by `project add`. Neither
// retired folder is among them.
func (p Paths) layoutDirs() []string {
	return []string{p.Root, p.ConfigDir(), p.Projects(), p.Runs()}
}

// projectDirs are the directories `project add` creates before cloning or
// initialising the project's repos.
func (p Paths) projectDirs(project string) []string {
	return []string{
		p.Project(project),
		p.Builders(project),
		p.Checkouts(project),
		p.Pulls(project),
		p.Workspace(project),
		filepath.Join(p.Workspace(project), ".claude"),
	}
}
