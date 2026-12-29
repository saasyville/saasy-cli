package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// The Architect's session is an interactive Claude Code session the Chief
// starts in a project's workspace. Its rules are the vendor's own settings
// file, rendered from the charter into the workspace's .claude/settings.json.
// saasy holds the rendered file to a floor: whatever the template says, the
// session may never write the charter's folder, the studio's git folder, the
// machine's config (its own folder whole, and its old place), the files saasy
// writes into the workspace, nor the machine's records folder and the
// project's three locks (the session writes a records clone of its own), nor
// the project's pulls folder or a folder the machine's config names for it to
// read alone. Every
// path it may never write is written in two lists, because the vendor enforces
// writes in two places and neither covers the other (verified against the
// vendor's docs 2026-10-05):
//
//   - sandbox.filesystem.denyWrite holds every process a shell command
//     starts, at the operating system, and nothing else: "The sandbox covers
//     shell commands only. Claude's file tools, MCP servers, and hooks run
//     outside it." Paths there are plain absolute paths, or patterns where
//     the floor closes a name at any depth (closeAgentFolders). A deny holds
//     inside a wider allow, and the sandbox matches the path a file is really
//     at, so each is written by its real location.
//   - permissions.deny holds the vendor's file tools, by Edit(...) rules and
//     no other: a Write(...) or NotebookEdit(...) rule "is accepted but never
//     consulted". An absolute path is written //path; a single slash would
//     anchor at the workspace. A deny rule applies to the path asked for and
//     to the path it resolves to, and wins over an allow from any settings
//     file, in every permission mode.
//
// Three more keys keep the sandbox a sandbox: failIfUnavailable (without it
// a sandbox that cannot start lets commands run unsandboxed),
// allowUnsandboxedCommands false (no retry outside), and no excludedCommands
// (a listed command runs with no filesystem restriction). filesystem.disabled
// cannot be set from a project's settings; it is refused here all the same.
// The vendor's local file beside the rendered one, which it writes itself
// and loads over it, outranks it a single value at a time, and its excluded
// commands merge with the rendered file's, so `saasy architect` starts no
// session while that file sets one of these keys to a value the floor does
// not allow or lists an excluded command (LocalLifts); its rule lists merge
// with the rendered file's, and the floor's denies hold whatever they add.
//
// The settings are in three parts. The floor holds only what a saasy promise
// rests on: reads as well as writes (the vendor's read fence,
// permissions.blockReadsOutsideWorkingDirectories, and the home folder's
// credential and history paths by name, in both layers again:
// sandbox.filesystem.denyRead, and Read(...) rules with an Edit(...) rule
// beside each), the commands its rules deny by their spelling (Bash(...)
// rules; the command floor below says what holds the other spellings),
// automatic approval off, with approval left to the rules and the mode
// (autoAllowBashIfSandboxed false, against the vendor's default), and bypass
// mode closed (disableBypassPermissionsMode). Deny rules hold in every
// permission mode, auto mode included (the vendor's permission-modes page).
// The second part is saasy's built-in defaults (defaults.go): what else is
// worth denying, rm and the interpreters among it, held here by group,
// reaching a template through .Defaults, and dropped by a charter's
// charter.toml. The third, the person's own settings, holds no deny. The mode
// the session starts in is the charter's, passed by `saasy architect` as a
// launch flag, since a project file's auto does not take effect; the template
// sets none.
//
// The rendered file names no folder the session works in: under the read fence
// the vendor counts no folder a project file names as a working folder, and
// leaves out a project file's sandbox write and read lists. A session's
// folders come from its launch alone, the --add-dir flags `saasy architect`
// passes. A charter's own template that names one is still held to the read
// floor (opensNoClosedRead).

// ArchitectFloor is the Architect's floor for a project, for the settings
// template to range over and the check to require (templates.Floor): what
// the session may never write, the paths it may never read
// (architectReadFolders, architectReadFiles, architectReadPatterns), each by
// a Read rule with an Edit rule beside it, and the commands its rules deny by
// their spelling (architectGitWrites and architectGitKeychain in each of
// their spellings, architectCommands, architectCommandPatterns), in that
// order in Deny.
// What it may never write is, under the config root p, everything that is the
// daemon's, the Chief's, or saasy's own, and not the session's. Folders:
// the charter clone, the studio clone's git folder, the workspace's vendor
// folder, the machine's records folder (the session writes a clone of its
// own), the project's pulls folder (below), the Builders' clones, the
// daemon's checkouts, the mirror's copy of
// the public repository (config.Paths.Mirror), the project's dependency
// cache, the run locks, the pause flags, what the fail-to-pass check keeps of
// the project, which the daemon tells of in saasy's name, the runs' working
// directories, the pinned tools, the machine's config in its own folder, the
// machine's places for runs, whose locks every daemon here counts, and the
// folder of every other project of the machine (others, by name), whole.
// Files: the
// config's old place, config.toml beside the folder, which a saasy before the
// folder reads, the workspace files saasy writes and the two it never writes
// but the vendor would load, the project's three locks (the serve lock, whose
// process ID the session must not choose; the charter lock; the records
// lock, which the daemon takes for every write), the machine's lock of the
// fail-to-pass check, whose text names the process that every daemon here may
// stop, and its pause flag for after hours, the machine's index with
// the files SQLite keeps beside it (the daemon and its runs read it as the
// truth about status and dependencies), the daemon's log and socket. What the
// session writes under the root is its own clone, its own index, the
// studio's files, and the workspace, none of which is here but the agent
// folders in them.
//
// Every path it may never write is written by its real location: the
// sandbox judges the canonical path, and the studio is reached from the
// workspace through a link. The folders on the way are resolved; the name
// itself is kept as written, since it is the name the floor closes, and what
// saasy writes at it is a plain file or folder (a link found there is
// replaced). A link at one of the names saasy does not write itself is
// refused: a deny on a link's name holds the link, not what it points to.
//
// credentials is the machine's credentials folder, closed by its real
// location (TrueLocation), in both layers, to reads and writes, as the other
// folders are (written to DenyWrite and DenyRead, with its Edit and Read
// rules), whether or not it lies under the root: a spelling of a session's
// folder in other letters is a folder the root's closure opens. The logins
// folder (config.Paths.Logins), which holds the subscription accounts'
// folders, is closed so after it, in both layers, to reads and writes.
//
// The project's pulls folder (config.Paths.Pulls), the copies of the pull
// requests' commits the session reads and the runs alone write, is closed
// whole after the files above, as a read is, gaining no agent folder's rules,
// whether or not it is there yet; where it is, it is the first of Reads, so
// that a charter's template that renders the reads carries it.
//
// grants are the machine's grants for the project and its reads
// (config.Project.Grants). Each read is closed whole after the pulls folder,
// by its real location, as the charter's folder is, and named in Reads; each
// grant is, with the workspace, the studio, the project's architect folder,
// and the temp folder, a folder the session writes that the floor does not
// close whole, in each of which every agent folder is closed
// (closeAgentFolders). A grant or a read that is not there, or whose real
// location a rule cannot carry, is left out (GrantedAt), as the launch leaves
// it out.
func ArchitectFloor(p config.Paths, project string, others []string, credentials string, grants ...config.Grant) (templates.Floor, error) {
	var floor templates.Floor
	workspace := p.Workspace(project)
	folders := []string{
		p.Charter(project), filepath.Join(p.Studio(project), ".git"), filepath.Join(workspace, WorkspaceSettingsDir), p.Records(project),
		p.Builders(project), p.Checkouts(project), p.Mirror(project), p.Cache(project), p.Locks(project), p.Paused(project), p.FailToPass(project),
		p.Runs(), p.Tools(), p.ConfigDir(),
	}
	// Every other project of the machine, whole: its records, its locks, its
	// Architect's clone, its workspace are that project's.
	for _, other := range others {
		if other != project {
			folders = append(folders, p.Project(other))
		}
	}
	files := []string{p.OldConfig(), filepath.Join(workspace, WorkspaceInstructions), filepath.Join(workspace, WorkspaceImport)}
	for _, name := range WorkspaceClosed {
		files = append(files, filepath.Join(workspace, name))
	}
	files = append(files, p.ServeLock(project), p.CharterLock(project), p.RecordsLock(project), p.FailToPassLock(), p.AfterHoursPause())
	files = append(files, p.IndexFiles()...)
	files = append(files, p.DaemonLog(), p.DaemonSocket())
	replaced := map[string]bool{
		filepath.Join(workspace, WorkspaceSettingsDir): true, filepath.Join(workspace, WorkspaceInstructions): true, filepath.Join(workspace, WorkspaceImport): true,
	}
	linked := func(path string) error {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("policy: %s is a link, and the floor closes it by its name: a write through the link would reach what it points to. Put the real folder or file there", path)
		}
		return nil
	}
	// The config in its folder is closed with the folder, and saasy reads it
	// through a link there: refused as the folder's link is.
	if err := linked(p.Config()); err != nil {
		return floor, err
	}
	add := func(path string, folder bool) error {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("policy: the floor path %q is not absolute", path)
		}
		path = filepath.Clean(path)
		if !replaced[path] {
			if err := linked(path); err != nil {
				return err
			}
		}
		dir, err := realPath(filepath.Dir(path))
		if err != nil {
			return fmt.Errorf("policy: the floor path %s: %w", path, err)
		}
		real := filepath.Join(dir, filepath.Base(path))
		if chars := Uncarried(real); chars != "" {
			return fmt.Errorf("policy: the floor path %s is at %s, which holds %s, which a permission rule cannot carry as written; %s", path, real, Characters(chars), plainerPath(p.Root, path))
		}
		rule := "Edit(" + rulePath(real)
		if folder {
			rule += "/**"
		}
		floor.DenyWrite = append(floor.DenyWrite, real)
		floor.Deny = append(floor.Deny, rule+")")
		return nil
	}
	for _, f := range folders {
		if err := add(f, true); err != nil {
			return floor, err
		}
	}
	for _, f := range files {
		if err := add(f, false); err != nil {
			return floor, err
		}
	}
	// The machine's places for runs: a daemon counts by the locks in the folder
	// how many go.
	if err := add(p.RunPlaces(), true); err != nil {
		return floor, err
	}
	// A read is closed whole, so it gains no agent folders' entries: those
	// are the grants' alone. The pulls folder is the session's read of
	// saasy's own, the first, where it is there; a link at its name is
	// refused by add.
	if err := add(p.Pulls(project), true); err != nil {
		return floor, err
	}
	if info, err := os.Stat(p.Pulls(project)); err == nil && info.IsDir() {
		floor.Reads = append(floor.Reads, floor.DenyWrite[len(floor.DenyWrite)-1])
	}
	var written []string
	for _, g := range grants {
		if !g.ReadOnly {
			written = append(written, g.Folder)
			continue
		}
		real, uncarried := GrantedAt(g.Folder)
		if real == "" || uncarried != "" || slices.Contains(floor.Reads, real) {
			continue
		}
		if err := add(real, true); err != nil {
			return floor, err
		}
		floor.Reads = append(floor.Reads, real)
	}
	if err := closeAgentFolders(&floor, p, project, written); err != nil {
		return floor, err
	}
	// The Codex runs' brokers' sockets, closed to every session: a broker swaps
	// its run's real login into what it carries.
	if err := add(p.BrokerSockets(), true); err != nil {
		return floor, err
	}
	// The subscription accounts' folders, closed to reads and writes as the
	// credentials folder is: each holds a login of Claude Code's own, which
	// only its account's Builders are opened, by name.
	if err := add(p.Logins(), true); err != nil {
		return floor, err
	}
	logins := floor.DenyWrite[len(floor.DenyWrite)-1]
	closed := ""
	if credentials != "" {
		real, err := TrueLocation(credentials)
		if err == nil {
			err = add(real, true)
		}
		if err != nil {
			return floor, err
		}
		closed = floor.DenyWrite[len(floor.DenyWrite)-1]
	}
	// Each read path's Edit rule beside its Read rule, though the vendor
	// documents that a read deny holds edits too, and one was seen to: so an
	// edit stays refused if a release stops holding edits by the read deny
	// alone.
	for _, name := range architectReadFolders {
		floor.DenyRead = append(floor.DenyRead, "~/"+name)
		floor.Deny = append(floor.Deny, "Read(~/"+name+"/**)", "Edit(~/"+name+"/**)")
	}
	for _, name := range append(append([]string{}, architectReadFiles...), architectReadPatterns...) {
		floor.DenyRead = append(floor.DenyRead, "~/"+name)
		floor.Deny = append(floor.Deny, "Read(~/"+name+")", "Edit(~/"+name+")")
	}
	// The logins folder's read rule after the home folder's, its Edit rule
	// beside it as theirs are; then the credentials folder's, as its Edit rule
	// is the last of the write paths'.
	floor.DenyRead = append(floor.DenyRead, logins)
	floor.Deny = append(floor.Deny, "Read("+rulePath(logins)+"/**)", "Edit("+rulePath(logins)+"/**)")
	if closed != "" {
		floor.DenyRead = append(floor.DenyRead, closed)
		floor.Deny = append(floor.Deny, "Read("+rulePath(closed)+"/**)")
	}
	verbs := slices.Concat(architectGitWrites, architectGitKeychain)
	for _, verb := range verbs {
		floor.Deny = append(floor.Deny, commandRule("git "+verb))
	}
	for _, option := range architectGitOptions {
		for _, verb := range verbs {
			// The twin with no closing *, for the bare verb, which a closing *
			// after another * does not match.
			floor.Deny = append(floor.Deny, commandRule("git "+option+" * "+verb), "Bash(git "+option+" * "+verb+")")
		}
	}
	for _, words := range architectCommands {
		floor.Deny = append(floor.Deny, commandRule(words))
	}
	for _, pattern := range architectCommandPatterns {
		floor.Deny = append(floor.Deny, "Bash("+pattern+")")
	}
	return floor, nil
}

// closeAgentFolders adds to floor, in both layers, every agent folder
// (AgentFolders) at any depth and in any letter case in each folder the
// Architect's session writes that the floor does not close whole: the
// workspace, the studio, the project's architect folder, the temp folder
// (sessionTemp), and each grant, the reads never among them. The harness
// loads skills, commands, and subagents from the .claude of every folder it
// is launched with, and a skill's hooks run outside the sandbox; Codex loads
// skills from .codex and .agents. A rename judges its two paths alone, and the
// sandbox holds a pattern's base folder against a move but not a folder no
// pattern covers, so an agent folder made in a folder the session writes and
// left open, the temp folder among them, would be carried past both layers by
// one rename into a closed one.
//
// Each folder is written by its real location, which the sandbox judges, and
// in the same form on every OS. One of saasy's own three, or the temp folder,
// whose real location a rule cannot carry is refused, naming the characters
// and what mends it; a grant that is not there, or whose real location a rule
// cannot carry, is left out (GrantedAt), as the launch leaves it out
// (charter.SessionFolders). For each folder F and each
// name, every letter of the name a bracket class of both cases
// (caseClasses), since the sandbox matches a pattern in the letter case
// written, and on macOS's default disk a folder of another case is the same
// folder: in DenyWrite F/**/<name>, so that none is made, and F/**/<name>/**,
// what is in one, as a clone's are closed (cloneClosed); in Deny, each with
// its Edit rule beside it, as every write path of the floor has. The pinned
// harness's Edit rules take a bracket class. On Linux the sandbox's write
// rules take literal paths alone and skip a pattern; the Edit rules hold
// there.
func closeAgentFolders(floor *templates.Floor, p config.Paths, project string, grants []string) error {
	var written []string
	for _, own := range []string{p.Workspace(project), p.Studio(project), p.Architect(project)} {
		real, err := realPath(own)
		if err != nil {
			return fmt.Errorf("policy: the folder %s, which the Architect's session writes: %w", own, err)
		}
		if chars := Uncarried(real); chars != "" {
			return fmt.Errorf("policy: the folder %s, which the Architect's session writes, is at %s, which holds %s, which a permission rule cannot carry as written; %s", own, real, Characters(chars), plainerPath(p.Root, own))
		}
		written = append(written, real)
	}
	tmp := tempFolder()
	if chars := Uncarried(tmp); chars != "" {
		return fmt.Errorf("policy: the temp folder %s, which the Architect's session writes, is at %s, which holds %s, which a permission rule cannot carry as written; make %s a folder, or a link to a plainer path", sessionTemp, tmp, Characters(chars), sessionTemp)
	}
	written = append(written, tmp)
	for _, grant := range grants {
		if real, uncarried := GrantedAt(grant); real != "" && uncarried == "" {
			written = append(written, real)
		}
	}
	seen := map[string]bool{}
	for _, dir := range written {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		for _, name := range AgentFolders {
			pattern := filepath.Join(dir, "**", caseClasses(name))
			for _, path := range []string{pattern, filepath.Join(pattern, "**")} {
				floor.DenyWrite = append(floor.DenyWrite, path)
				floor.Deny = append(floor.Deny, "Edit("+rulePath(path)+")")
			}
		}
	}
	return nil
}

// ClosesConfigDir reports whether the settings saasy last wrote into the
// project's workspace close the machine's config folder, in both layers as
// ArchitectFloor writes it: its real location in sandbox.filesystem.denyWrite
// and its Edit(//<folder>/**) rule in permissions.deny. A workspace with no
// settings, or with settings that are not JSON, does not. It is what a move of
// the config into the folder waits for (config.Move), so that the session's
// floor holds the file from the moment it lands.
func ClosesConfigDir(p config.Paths, project string) (bool, error) {
	raw, err := os.ReadFile(filepath.Join(p.Workspace(project), WorkspaceSettings))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	dir, err := realPath(filepath.Dir(p.ConfigDir()))
	if err != nil {
		return false, err
	}
	real := filepath.Join(dir, filepath.Base(p.ConfigDir()))
	var written struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
		Sandbox struct {
			Filesystem struct {
				DenyWrite []string `json:"denyWrite"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if json.Unmarshal(raw, &written) != nil {
		return false, nil
	}
	return slices.Contains(written.Permissions.Deny, "Edit("+rulePath(real)+"/**)") && slices.Contains(written.Sandbox.Filesystem.DenyWrite, real), nil
}

// The read floor: the home folder's credential and history paths, closed to
// reading by name, beside the vendor's read fence, which closes every path
// outside the session's working folders, the ones it is launched with. Each is
// written in the vendor's home form, ~/, which a permission rule and a sandbox
// path both read as the home folder of the user who starts the session (the
// vendor's docs, read raw 2026-10-05), so the list is the same on every
// machine, and the vendor applies a rule to the path asked for and to the path
// it resolves to.
var (
	// architectReadFolders are closed whole.
	architectReadFolders = []string{
		".ssh", ".aws", ".gnupg", ".config", ".credentials", ".infisical",
		// Codex's login, its settings, and its sessions' transcripts.
		".codex",
		// The shells' saved sessions on macOS, each with its history.
		".bash_sessions", ".zsh_sessions",
		"Library",
	}
	// architectReadFiles are closed one by one: credentials; the shells', the
	// common interpreters', less's, and vim's histories; and the vendor's own
	// files that hold its login, its settings (whose env key can carry a
	// token), and the history of every prompt, not its folder whole, where the
	// session keeps its own memory.
	architectReadFiles = []string{
		".netrc", ".git-credentials", ".npmrc", ".docker/config.json",
		".bash_history", ".zsh_history", ".sh_history", ".history", ".local/share/fish/fish_history",
		".python_history", ".node_repl_history", ".psql_history", ".mysql_history", ".sqlite_history",
		".lesshst", ".viminfo",
		".claude.json", ".claude/.credentials.json", ".claude/settings.json", ".claude/settings.local.json", ".claude/history.jsonl",
	}
	// architectReadPatterns are closed wherever they match under the home
	// folder: the env files of every project there. A pattern is the vendor's
	// to match; the check of the folders a charter's template names judges the
	// floor's plain paths alone (opensNoClosedRead).
	architectReadPatterns = []string{"**/.env", "**/.env.*"}
)

// The command floor: what a saasy promise rests on, the person's merges, the
// person's logins unread, and the rules applying. A Bash(...) rule holds its
// own spelling alone. architectGitWrites are the git writes, and the second
// spelling of three of them (pull is fetch then merge; switch and restore are
// checkout's two halves), each denied as written plainly, Bash(git push *),
// and as the session writes git, with a folder or a setting before the verb
// (architectGitOptions): Bash(git -C * push *), Bash(git -c * push *), each
// with a twin that has no closing *, Bash(git -C * push), since a closing *
// matches the bare command only where it is the rule's only wildcard: Bash(git
// -C * push *) leaves git -C <dir> push, with nothing after the verb, to its
// twin. A verb is denied whole, so the read forms of clean, stash, tag, and
// worktree (git clean -n, git stash list, git tag -l, git worktree list) are
// denied with it. A * in the middle of a rule spans words, so these deny a
// read-only command that names the verb after the option as well: git -C <dir>
// log --grep push among them. architectGitKeychain are git's keychain readers,
// in the same spellings. architectCommands are denied by their words: the code
// hosts' tools, which can merge with the person's account; the shells, and the
// shell's own ways to run a string, which the vendor does not strip before it
// matches a rule (allowed, exec would run any command of the floor unasked);
// the programs whose job is to run another command, which a rule on the
// command they run cannot see; and the keychain's reader, since the sandbox
// cannot close the keychain as a file. architectCommandPatterns are find's two
// forms that run a command, with a path before them and, as GNU find takes
// them, with none; find itself stays allowable. rm, find's deleting forms, and
// the interpreters are saasy's built-in defaults, which a charter may drop
// (architectDefaults).
//
// Every rule by words is written Bash(<words> *) (commandRule), the vendor's
// documented equal of Bash(<words>:*): it matches the words whole with any
// arguments, and nothing longer (Bash(r *) leaves rg alone), and the words
// alone only where the closing * is the rule's only wildcard, which is why the
// git writes after an option have twins. The :* form is not written, since the
// vendor reads Bash(<word>:*), for a word that names a field of the Bash
// tool's input, as a rule on that field: Bash(timeout:*) denied the tool's own
// timeout parameter, and not the program.
//
// No rule is a boundary: /usr/bin/git push, sh -c 'git push', and an option
// before a write verb (git --no-pager push, git -P push, git --git-dir=.git
// push) are other commands to a rule. The vendor strips timeout, time, nice,
// nohup, stdbuf, command, builtin, and zsh's noglob before it matches a rule,
// and none of them is here: the rule on the command they start holds it. It
// does not strip command -v. It strips a bare xargs too, and xargs is here for
// its forms with an option. The check refuses an allow or ask rule that a
// floor rule denies, one that widens the floor's own spellings, and one
// spelled past them (liftsNoFloor); it cannot see every spelling, and an
// option before a write verb is neither caught nor refused. What holds the
// rest is the sandbox, for a write outside the session's folders; the
// session's lack of credentials; and the mode's prompt or its classifier,
// which a command no rule allows goes to. A hook that checks commands is a
// later option.
var (
	architectGitWrites = []string{
		"add", "commit", "push", "fetch", "pull", "checkout", "switch", "restore", "merge", "rebase", "reset",
		"clean", "stash", "branch -d", "branch -D", "tag", "worktree",
	}
	architectGitKeychain = []string{"credential", "credential-osxkeychain"}
	architectGitOptions  = []string{"-C", "-c"}
	architectCommands    = []string{
		"gh", "glab", "hub", "lab",
		"sh", "bash", "zsh", "dash", "ksh", "csh", "tcsh", "fish", "pwsh", "powershell", "rbash", "busybox", "nocorrect",
		"exec", "eval", "source", "trap",
		"xargs", "env", "awk", "gawk", "mawk", "nawk", "goawk", "bioawk", "parallel", "watch", "entr", "watchexec",
		"setsid", "unbuffer", "daemonize", "chronic", "ifne", "pee", "chroot", "unshare", "nsenter", "firejail",
		"rlwrap", "script", "expect",
		"caffeinate", "xcrun", "arch", "taskpolicy", "sandbox-exec", "ionice", "flock", "chrt", "taskset",
		"security",
	}
	// saasy login and saasy records migrate with anything after them, after a
	// global flag, and by any path to the binary, in patterns that end in a
	// bare * as find's do (repo gotchas). Each command refuses a session
	// itself.
	architectCommandPatterns = []string{
		"find * -exec*", "find -exec*", "saasy login*", "saasy -* login*", "*/saasy login*", "*/saasy -* login*",
		"saasy records migrate*", "saasy -* records migrate*", "*/saasy records migrate*", "*/saasy -* records migrate*",
	}
)

// commandRule is the rule of a command by its words, as saasy writes every
// one it renders (the floor's, the defaults', a charter's deny_commands):
// Bash(<words> *).
func commandRule(words string) string { return "Bash(" + words + " *)" }

// architectModes are the permission modes a rendered file may start the
// session in: the vendor's documented modes, manual among them (the alias of
// default), but bypassPermissions, which the floor closes. A value the vendor
// refuses may make it skip the entry or the whole file, the floor with it
// (verified 2026-10-01), so a mode this saasy does not know is refused too.
var architectModes = []string{"default", "manual", "acceptEdits", "plan", "auto", "dontAsk"}

// DefaultArchitectMode is the mode the Architect's session starts in where the
// charter names none.
const DefaultArchitectMode = "auto"

// CheckArchitectMode holds the mode a charter starts the Architect's session
// in to the harness's modes, the ones a rendered file may name: bypassPermissions,
// which the floor closes, is refused, and so is a mode this saasy does not
// know, each written out.
func CheckArchitectMode(mode string) error {
	switch {
	case mode == "bypassPermissions":
		return errors.New(`mode "bypassPermissions" is closed by the floor ("disableBypassPermissionsMode": "disable"), and the session is never started in it; name another mode, or leave mode out for ` + DefaultArchitectMode)
	case !slices.Contains(architectModes, mode):
		return fmt.Errorf("mode %q is not one of the modes %s", mode, strings.Join(architectModes, ", "))
	}
	return nil
}

// The names of the files saasy writes into a workspace for the Architect's
// session: the instructions, the vendor's file that imports them, and the
// vendor's settings folder, which the floor closes whole, since the vendor
// loads skills, hooks, rules, and agents from it as it does settings.
const (
	WorkspaceInstructions = "AGENTS.md"
	WorkspaceImport       = "CLAUDE.md"
	WorkspaceSettingsDir  = ".claude"
	WorkspaceSettings     = ".claude/settings.json"
)

// WorkspaceClosed are the names in a workspace that saasy never writes and the
// floor closes all the same, since the vendor would load them into the session
// as it loads the written files: CLAUDE.local.md is read as instructions
// beside CLAUDE.md with no prompt and no trust step, and .mcp.json names
// servers the vendor starts. They are not meant to exist; one that is a link
// is refused with the floor.
var WorkspaceClosed = []string{"CLAUDE.local.md", ".mcp.json"}

// floorSafe is what a floor path may be made of to be written into a
// permission rule as it is: ruleSafe's characters and a space. The rule
// syntax is gitignore's, which reads *, ?, [, and ] as a pattern and has no
// escape for them; how the pinned harness reads any other character in a
// rule is not known.
var floorSafe = regexp.MustCompile(`^[A-Za-z0-9._/@+=,\- ]+$`)

// Uncarried are the characters of path floorSafe leaves out, each once, in
// the order met, "" where a rule carries it as it is. It is the one judgement
// of a path for a rule: the floor's own paths, the folders the session
// writes, and each grant and read (GrantedAt).
func Uncarried(path string) string {
	var chars []rune
	for _, r := range path {
		if !floorSafe.MatchString(string(r)) && !slices.Contains(chars, r) {
			chars = append(chars, r)
		}
	}
	return string(chars)
}

// Characters are characters Uncarried found, as a message names them: each
// quoted as Go quotes one, so that a character that draws nothing is written
// out.
func Characters(chars string) string {
	quoted := make([]string, 0, len(chars))
	for _, r := range chars {
		quoted = append(quoted, strconv.QuoteRune(r))
	}
	return strings.Join(quoted, ", ")
}

// GrantedAt is where a grant or a read leads on this machine, one judgement
// for the floor (ArchitectFloor) and the folders `saasy architect` hands the
// session (charter.SessionFolders), so that the two never disagree: real, the
// folder with every link resolved, "" where it is not there; and uncarried,
// the characters of real a permission rule cannot carry (Uncarried). Either
// way it is left out of both, as a grant that is not there is: the session's
// shell writes there only where another folder it writes holds it, whose own
// entries then close its agent folders. A grant is a convenience, and one in
// a folder whose name holds an accent or a parenthesis stops nothing but
// itself.
func GrantedAt(folder string) (real, uncarried string) {
	real, err := filepath.EvalSymlinks(filepath.Clean(folder))
	if err != nil {
		return "", ""
	}
	return real, Uncarried(real)
}

// sessionTemp is the temp folder the Architect's session's commands write, by
// the name its two writers give it: the sandbox runtime's /tmp/claude and the
// harness's own /tmp/claude-<uid>, which it hands its sandboxed commands as
// TMPDIR, each where neither CLAUDE_CODE_TMPDIR nor CLAUDE_TMPDIR names
// another, which `saasy architect` hands neither of. Its real location is
// /private/tmp on macOS, and never the user's own TMPDIR.
const sessionTemp = "/tmp"

// tempFolder is sessionTemp by its real location, which the sandbox judges:
// its links resolved where this process may look at it, and otherwise, as
// inside a Builder's session or the gate, which close /tmp even to a look,
// where the system's own link leads on macOS, /private/tmp, or /tmp as it is
// elsewhere.
func tempFolder() string {
	if real, err := filepath.EvalSymlinks(sessionTemp); err == nil {
		return real
	}
	if runtime.GOOS == "darwin" {
		return "/private/tmp"
	}
	return sessionTemp
}

// plainerPath is what mends a path the floor names, written as path, whose
// real location holds a character a rule cannot carry: where the config root
// leads to such a place, the root put at a plainer path; where a link under
// the root, path's own name or a folder on its way, leads there, that link
// named and the folder itself put in its place; and otherwise, a folder
// outside the root, the folder put at a plainer path.
func plainerPath(root, path string) string {
	root = filepath.Clean(root)
	if real, err := realPath(root); err == nil && Uncarried(real) != "" {
		if Uncarried(root) == "" {
			return fmt.Sprintf("the config root %s leads to %s, which holds them: put the config root at a plainer path", root, real)
		}
		return fmt.Sprintf("the config root %s holds them: put the config root at a plainer path", root)
	}
	for dir := filepath.Clean(path); strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Sprintf("%s is a link that leads there: put the folder itself at %s in its place", dir, dir)
		}
	}
	return "put the folder at a plainer path"
}

// realPath is path with every link on it resolved, for a path that may not
// exist yet: the longest prefix that does is resolved, and the rest joined
// to it as written.
func realPath(path string) (string, error) {
	path = filepath.Clean(path)
	rest := ""
	for {
		real, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", fmt.Errorf("no folder on the way to %s exists", path)
		}
		rest = filepath.Join(filepath.Base(path), rest)
		path = parent
	}
}

// object is one JSON object of a settings file, its members by name as
// written. The vendor's file has many more keys than the floor judges; only
// the ones the floor needs are looked up, by their exact names.
type object map[string]json.RawMessage

// CheckArchitectSettings holds a rendered settings file to the floor: it is
// exactly one JSON object, read as the vendor reads it (a name matched by its
// exact spelling, no member given twice, nothing after the value); the sandbox
// is on and stays on (enabled and failIfUnavailable true,
// allowUnsandboxedCommands and autoAllowBashIfSandboxed false, no
// excludedCommands, filesystem isolation not disabled); every entry of the
// floor is in the list it belongs to, as written; the read fence is on and
// bypass mode closed, and the session does not start in a mode the vendor
// would refuse; no allow or ask rule is one the floor denies, one wider than
// the floor's own spellings, or one spelled past them, its program word no
// plain command name or a quote or a backslash in it (liftsNoFloor), an Edit
// rule over a read's folder among them; and no folder the file names
// (additionalDirectories, allowWrite, allowRead) holds the home folder or
// opens a path the floor closes to reading, nor one the first two open to
// writing a read (opensNoClosedRead). home
// is the home folder of the user who starts the session. Nothing is written
// into a workspace from a file this refuses.
//
// Every refusal names what it quotes of the file, a rule, a value, a key, or a
// path, with %q, so that a control or direction character a draft holds is
// written out and cannot start a line or move the terminal: the refusal is
// printed by `saasy charter apply` before the draft is shown. What the floor
// itself names is saasy's own text.
//
// It returns, beside its refusal, the paths it could not look at from here,
// each compared by its path as written alone (opensNoClosedRead), for the
// caller to say: none is a refusal.
//
// The reading is stricter than Go's own on purpose: encoding/json folds the
// case of a name and takes the last of two members with one name, while a
// JavaScript reader keeps exact names and the last member silently, so a file
// the two read differently is a file whose floor was checked on bytes the
// vendor does not see.
func CheckArchitectSettings(raw []byte, floor templates.Floor, home string) ([]string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("the rendered settings are empty")
	}
	if !json.Valid(raw) {
		return nil, errors.New("the rendered settings are not one JSON value the vendor would read")
	}
	if err := noDuplicateNames(raw); err != nil {
		return nil, err
	}
	var top object
	if json.Unmarshal(raw, &top) != nil {
		return nil, errors.New("the rendered settings are not a JSON object the vendor would read")
	}
	sandbox, err := top.object("sandbox")
	if err != nil {
		return nil, err
	}
	if err := sandbox.mustBeBool("sandbox", "enabled", true, `the rendered settings do not turn the sandbox on: "sandbox": {"enabled": true} is the floor`); err != nil {
		return nil, err
	}
	if err := sandbox.mustBeBool("sandbox", "failIfUnavailable", true, `the rendered settings let the session run with no sandbox when one cannot start: "sandbox": {"failIfUnavailable": true} is the floor`); err != nil {
		return nil, err
	}
	if err := sandbox.mustBeBool("sandbox", "allowUnsandboxedCommands", false, `the rendered settings let a command be retried outside the sandbox: "sandbox": {"allowUnsandboxedCommands": false} is the floor`); err != nil {
		return nil, err
	}
	if err := sandbox.mustBeBool("sandbox", "autoAllowBashIfSandboxed", false, `the rendered settings let a sandboxed command run with no rule asked, the vendor's default: "sandbox": {"autoAllowBashIfSandboxed": false} is the floor`); err != nil {
		return nil, err
	}
	excluded, err := sandbox.strings("sandbox", "excludedCommands")
	if err != nil {
		return nil, err
	}
	if len(excluded) > 0 {
		return nil, fmt.Errorf("the rendered settings take %d command pattern(s) out of the sandbox (sandbox.excludedCommands), and a command outside it writes wherever the user may; the floor has none", len(excluded))
	}
	filesystem, err := sandbox.object("filesystem")
	if err != nil {
		return nil, err
	}
	if raw, set := filesystem["disabled"]; set && string(bytes.TrimSpace(raw)) != "false" {
		return nil, errors.New("the rendered settings turn filesystem isolation off (sandbox.filesystem.disabled), which lifts every write denial")
	}
	denyWrite, err := filesystem.strings("sandbox.filesystem", "denyWrite")
	if err != nil {
		return nil, err
	}
	for _, path := range floor.DenyWrite {
		if !slices.Contains(denyWrite, path) {
			return nil, fmt.Errorf("the rendered settings do not deny every process of the session a write to %s: it must be listed in sandbox.filesystem.denyWrite, as written here (the template's .Floor.DenyWrite holds every such path)", path)
		}
	}
	denyRead, err := filesystem.strings("sandbox.filesystem", "denyRead")
	if err != nil {
		return nil, err
	}
	for _, path := range floor.DenyRead {
		if !slices.Contains(denyRead, path) {
			return nil, fmt.Errorf("the rendered settings do not deny every process of the session a read of %s: it must be listed in sandbox.filesystem.denyRead, as written here (the template's .Floor.DenyRead holds every such path)", path)
		}
	}
	allowWrite, err := filesystem.strings("sandbox.filesystem", "allowWrite")
	if err != nil {
		return nil, err
	}
	allowRead, err := filesystem.strings("sandbox.filesystem", "allowRead")
	if err != nil {
		return nil, err
	}
	permissions, err := top.object("permissions")
	if err != nil {
		return nil, err
	}
	deny, err := permissions.strings("permissions", "deny")
	if err != nil {
		return nil, err
	}
	for _, rule := range floor.Deny {
		if !slices.Contains(deny, rule) {
			return nil, fmt.Errorf("the rendered settings do not carry the floor's rule %s: it must be listed in permissions.deny, as written here (the template's .Floor.Deny holds every such rule)", rule)
		}
	}
	for _, rule := range deny {
		if tool, _, ok := strings.Cut(rule, "("); ok && (tool == "Write" || tool == "NotebookEdit" || tool == "MultiEdit") {
			return nil, fmt.Errorf("the rendered settings carry the rule %q, and the vendor never consults a %s rule with a path: write it as an Edit(...) rule, which covers every file tool", rule, tool)
		}
	}
	if err := permissions.mustBeBool("permissions", "blockReadsOutsideWorkingDirectories", true, `the rendered settings let the session read outside its working folders: "permissions": {"blockReadsOutsideWorkingDirectories": true} is the floor`); err != nil {
		return nil, err
	}
	if raw, set := permissions["disableBypassPermissionsMode"]; !set || jsonString(raw) != "disable" {
		return nil, errors.New(`the rendered settings leave bypassPermissions mode open, --dangerously-skip-permissions among its ways in: "permissions": {"disableBypassPermissionsMode": "disable"} is the floor`)
	}
	if raw, set := permissions["defaultMode"]; set {
		mode, isString := jsonStringOK(raw)
		switch {
		case mode == "bypassPermissions":
			return nil, errors.New(`the rendered settings start the session in bypassPermissions, which the floor closes ("disableBypassPermissionsMode": "disable"); leave defaultMode out, and the session starts in the user's own mode or, failing that, the vendor's default`)
		case !isString || !slices.Contains(architectModes, mode):
			shown := fmt.Sprintf("%q", mode)
			if !isString {
				shown = fmt.Sprintf("the JSON value %q", bytes.TrimSpace(raw))
			}
			return nil, fmt.Errorf("the rendered settings' permissions.defaultMode is %s, not one of the modes %s: a value the vendor refuses may make it skip the entry or the whole file, the floor with it, so a mode this saasy does not know is refused", shown, strings.Join(architectModes, ", "))
		}
	}
	floorRules := readFloor(floor)
	for _, key := range []string{"allow", "ask"} {
		rules, err := permissions.strings("permissions", key)
		if err != nil {
			return nil, err
		}
		for _, rule := range rules {
			if err := liftsNoFloor(rule, key, floorRules); err != nil {
				return nil, err
			}
		}
	}
	additional, err := permissions.strings("permissions", "additionalDirectories")
	if err != nil {
		return nil, err
	}
	return opensNoClosedRead([]folderList{
		{"permissions.additionalDirectories", additional, true},
		{"sandbox.filesystem.allowWrite", allowWrite, true},
		{"sandbox.filesystem.allowRead", allowRead, false},
	}, floor, home)
}

// architectHeld are the keys the vendor's local settings file is judged on
// (LocalLifts), each by the names on its way down, with the one value the
// floor's own rule allows there, as JSON writes it: each key of one value
// CheckArchitectSettings holds, at the value it holds it to, and
// sandbox.excludedCommands, the list it holds empty, since the local file's
// entries merge with the shared file's and each takes a command out of the
// sandbox. The starting mode, permissions.defaultMode, is not among them: the
// launch's --permission-mode sets the mode and outranks a settings file's, and
// bypass mode stays closed by disableBypassPermissionsMode, which is.
var architectHeld = []struct {
	key   []string
	floor string
}{
	{[]string{"sandbox", "enabled"}, "true"},
	{[]string{"sandbox", "failIfUnavailable"}, "true"},
	{[]string{"sandbox", "allowUnsandboxedCommands"}, "false"},
	{[]string{"sandbox", "autoAllowBashIfSandboxed"}, "false"},
	{[]string{"sandbox", "excludedCommands"}, "[]"},
	{[]string{"sandbox", "filesystem", "disabled"}, "false"},
	{[]string{"permissions", "blockReadsOutsideWorkingDirectories"}, "true"},
	{[]string{"permissions", "disableBypassPermissionsMode"}, `"disable"`},
}

// LocalLifts names each key of architectHeld that the workspace's local
// settings file, the vendor's own, sets to a value the floor does not allow,
// read by exact names as the vendor reads them: the vendor loads that file
// over the shared one, a single value there outranking the shared file's, and
// its excluded commands merging with the shared file's. Each is judged by the
// floor's own rule, as CheckArchitectSettings judges the rendered file, and
// not against the rendered file's value: a key left out leaves the shared
// file's value, and one at the value the floor allows passes, whatever the
// rendered file says. The starting mode is not judged (architectHeld). The
// other rule lists are not judged either: they merge, and the floor's denies
// hold whatever the file adds. A key on the way that the local file sets to
// anything but an object is named in place of the keys under it. A local file
// that is not one JSON object is an error.
func LocalLifts(local []byte) ([]string, error) {
	var top object
	if !json.Valid(local) || json.Unmarshal(local, &top) != nil || top == nil {
		return nil, errors.New("it is not one JSON object")
	}
	var lifted []string
	for _, held := range architectHeld {
		key := held.key
		got, at, set := top.at(key)
		if !set {
			continue
		}
		if at != len(key) || !sameValue(got, json.RawMessage(held.floor)) {
			if name := strings.Join(key[:at], "."); !slices.Contains(lifted, name) {
				lifted = append(lifted, name)
			}
		}
	}
	return lifted, nil
}

// at is the value under the names of key, by exact names, and how many of
// them it went down; set is false where one is absent. A value on the way
// that is not an object is returned in place of the one under it.
func (o object) at(key []string) (json.RawMessage, int, bool) {
	for i, name := range key {
		raw, set := o[name]
		if !set {
			return nil, i, false
		}
		if i == len(key)-1 {
			return raw, len(key), true
		}
		var sub object
		if json.Unmarshal(raw, &sub) != nil || sub == nil {
			return raw, i + 1, true
		}
		o = sub
	}
	return nil, 0, false
}

// sameValue reports whether two JSON values are one; an absent one is the
// same as no other.
func sameValue(a, b json.RawMessage) bool {
	var x, y any
	if a == nil || b == nil || json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// jsonString is a JSON string value decoded, "" when raw is not one.
func jsonString(raw json.RawMessage) string {
	s, _ := jsonStringOK(raw)
	return s
}

// jsonStringOK is a JSON string value decoded, and whether raw is one: null
// is not, though Go decodes it into a string as "".
func jsonStringOK(raw json.RawMessage) (string, bool) {
	var s string
	if string(bytes.TrimSpace(raw)) == "null" || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// liftsNoFloor refuses an allow or ask rule by its text, and does not try to
// prove what else it can match: one a floor rule denies (covers), which lets
// nothing run, a deny winning over an allow or an ask in every mode and from
// every settings file, and is refused so that a charter that meant to lift the
// floor is told it cannot; one wider than a floor command's own spelling
// (widerThan: Bash(git:*), Bash(git -C:*), Bash(git branch:*), a bare Bash,
// Bash(*)); and, for a Bash rule, one spelled past the floor's rules
// (spelledPast): its program word, a closing :* cut and its words broken at
// any white space, setting a variable, naming a path, or anything else but a
// plain command name (a letter or a digit, then letters, digits, and ._+-), a
// quote or a backslash anywhere in it, or its words parted by anything but
// single spaces. Such a rule reaches commands the floor's rules cannot see,
// each of which names a command by its name, and no session needs one. A Bash
// rule's words are compared as written and then folded to lower case, since a
// disk that minds no case runs BASH as bash; the floor rule a refusal names is
// the first that matches as written, so git -c x commit is named by git -c *
// commit * and not by git -C * commit *. It reads a rule in either of the
// vendor's forms, Bash(<words>:*) and Bash(<words> *), as the vendor matches
// it (bashPattern), and refuses as denied a rule that lets a twin's bare verb
// run (runsBare: Bash(git -C *push) of Bash(git -C * push)). A Bash rule holds
// its own spelling alone, and the check cannot see every spelling: an option
// before a write verb (git --no-pager push, git -P push) is not caught, and a
// rule that names one is not refused.
func liftsNoFloor(rule, key string, floor []floorRule) error {
	folds := []bool{false, true}
	denied := func(f floorRule) error {
		return fmt.Errorf("the rendered settings list %q under permissions.%s, which the floor's rule %s denies: the floor is saasy's, and a deny wins in every mode and from every settings file, so no charter lifts it; take the rule out", rule, key, f.rule)
	}
	for _, fold := range folds {
		for _, f := range floor {
			if f.covers(rule, fold) {
				return denied(f)
			}
		}
	}
	spec, isBash := bashSpec(rule)
	if !isBash {
		return nil
	}
	for _, fold := range folds {
		if f, wider := widerThan(spec, floor, fold); wider {
			lets := "lets that command run unasked"
			if key == "ask" {
				lets = "puts that command to a prompt, where a yes runs it,"
			}
			return fmt.Errorf("the rendered settings list %q under permissions.%s, which is wider than the floor's rule %s: a Bash rule holds its own spelling alone, so this one %s in a spelling no floor rule names (another option before its verb); name the commands it is for", rule, key, f.rule, lets)
		}
	}
	for _, fold := range folds {
		if f, bare := runsBare(spec, floor, fold); bare {
			return denied(f)
		}
	}
	if why := spelledPast(spec); why != "" {
		return fmt.Errorf("the rendered settings list %q under permissions.%s, which %s: a rule so spelled reaches commands the floor's rules cannot see, each of which names a command by its name, and no rule a session needs is spelled so; name the command plainly", rule, key, why)
	}
	return nil
}

// assignment is a shell word that sets a variable: NAME=value, NAME+=value.
var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

// spelledPast says how a Bash rule's spec is spelled past the floor's rules,
// "" when it is not, by its program word: the first of its words, once a
// closing :* is cut, broken at any white space. That word sets a variable, is
// a path, or is anything else but a plain command name (a shell's \rm, =rm,
// >x, or a *); or the spec holds a quote or a backslash anywhere; or its words
// are parted by anything but single spaces, a tab, two spaces, or white space
// before or after them, which the floor's rules, written with single spaces,
// are compared past. The bare tool, with no word, is widerThan's.
func spelledPast(spec string) string {
	body := strings.TrimSuffix(spec, ":*")
	words := strings.Fields(body)
	if len(words) == 0 {
		return ""
	}
	switch program := words[0]; {
	case assignment.MatchString(program):
		return "sets a variable before its command"
	case strings.Contains(program, "/"):
		return "names its program by a path"
	case strings.ContainsAny(spec, `'"\`):
		return "holds a quote or a backslash"
	case !plainCommand.MatchString(program):
		return fmt.Sprintf("names its program by %q, which is not a plain command name (a letter or a digit, then letters, digits, and ._+-)", program)
	case body != strings.Join(words, " "):
		return "parts its words by something other than one space (a tab, two spaces, or a space before or after them)"
	}
	return ""
}

// floorRule is one rule of the floor's deny list, read once for the check
// of every allow and ask rule: its tool and spec, and for a Bash rule the
// commands it matches (bashPattern), as written and folded, and, when it is
// written by its words, Bash(<words> *) (closed) or a twin's Bash(<words>),
// those words and a command it denies: its words, each * in them a word no
// rule names. find's rules are patterns, not words, and have no such command: they deny find's running
// forms whatever an allow says, and Bash(find *) stays allowed.
type floorRule struct {
	rule, tool, spec string
	commands, folded *regexp.Regexp
	words, sample    string
	closed           bool
}

// readFloor reads the floor's deny list for the check.
func readFloor(floor templates.Floor) []floorRule {
	rules := make([]floorRule, 0, len(floor.Deny))
	for _, rule := range floor.Deny {
		f := floorRule{rule: rule}
		f.tool, f.spec, _ = ruleParts(rule)
		if f.tool == "Bash" {
			f.commands, f.folded = bashPattern(f.spec, false), bashPattern(f.spec, true)
			words, closed := strings.CutSuffix(f.spec, " *")
			if words != "" && (closed || !strings.HasSuffix(f.spec, "*")) {
				f.words, f.closed, f.sample = words, closed, strings.ReplaceAll(words, "*", "\x00")
			}
		}
		rules = append(rules, f)
	}
	return rules
}

// matching is the commands a floor rule matches, folded to lower case or as
// written.
func (f floorRule) matching(fold bool) *regexp.Regexp {
	if fold {
		return f.folded
	}
	return f.commands
}

// widerThan returns the first floor command, of a rule Bash(<words> *), that
// the Bash rule whose spec this is allows with an argument, its words
// compared folded to lower case or as written: the bare tool and a rule of *
// alone allow every one; any other rule, one whose words are a prefix of the
// command's (git:* of git push *) or reach them through a * (* push * of git
// push *, though it leaves the bare git push alone, as the vendor reads it).
func widerThan(spec string, floor []floorRule, fold bool) (floorRule, bool) {
	bare := strings.Trim(spec, " *:") == ""
	var matches *regexp.Regexp
	if !bare {
		matches = bashPattern(spec, fold)
	}
	for _, f := range floor {
		if f.closed && (bare || matches.MatchString(f.sample+" x")) {
			return f, true
		}
	}
	return floorRule{}, false
}

// runsBare returns the first twin of the floor, Bash(git -C * push), whose
// command, the bare verb, the Bash rule whose spec this is allows: Bash(git -C
// *push), which no rule written by its words covers, and which lets the bare
// verb run as the twin's closed sibling does not.
func runsBare(spec string, floor []floorRule, fold bool) (floorRule, bool) {
	matches := bashPattern(spec, fold)
	for _, f := range floor {
		if f.words != "" && !f.closed && matches.MatchString(f.sample) {
			return f, true
		}
	}
	return floorRule{}, false
}

// bashSpec is what a Bash rule matches: the text between its parentheses,
// "" for the bare tool, which matches every command.
func bashSpec(rule string) (string, bool) {
	if rule == "Bash" {
		return "", true
	}
	tool, spec, ok := ruleParts(rule)
	return spec, ok && tool == "Bash"
}

// bashPattern is the commands a Bash rule's spec matches, as the vendor
// matches one: a closing :* or " *" stands for the words alone or followed by
// arguments where it is the rule's only *, and in a rule with another * for a
// space and what follows it, so that git -C * push * matches git -C . push
// origin and not git -C . push; any other * spans anything, words included.
// With fold, letters match in either case.
func bashPattern(spec string, fold bool) *regexp.Regexp {
	body, closed := closing(spec)
	parts := strings.Split(body, "*")
	for i, part := range parts {
		parts[i] = regexp.QuoteMeta(part)
	}
	flags := "(?s)"
	if fold {
		flags = "(?is)"
	}
	expr := flags + "^" + strings.Join(parts, ".*")
	switch {
	case closed && len(parts) == 1:
		expr += "(?: .*)?"
	case closed:
		expr += " .*"
	}
	return regexp.MustCompile(expr + "$")
}

// closing cuts a Bash rule's closing :* or " *" from its spec, and says
// whether it had one.
func closing(spec string) (string, bool) {
	if body, ok := strings.CutSuffix(spec, ":*"); ok {
		return body, true
	}
	return strings.CutSuffix(spec, " *")
}

// covers reports whether the floor's rule f denies what the rule r names, read
// as text: the same rule; for a Bash rule, its words, a closing :* or " *"
// cut, broken at any white space, joined by one space, and with fold compared
// in either case, which are f's own in either of the vendor's forms (git -C *
// push:* of git -C * push *; a twin's, git -C * PUSH of git -C * push, when
// folded), which f matches as the vendor reads it (bashPattern) when they hold
// no * (bash -c x, BASH:* when folded, and bash * of bash *, git -C . push of
// the twin git -C * push, find . -exec ls of find * -exec*), and which, cut at
// their first *, a floor rule Bash(<words> *) matches followed by a space when
// they hold one (bash *.sh, bash -c /tmp/*, git push * --force, and git -C /x
// push * of bash *, git push *, and git -C * push *); for a Read or Edit rule,
// the same path or, when f closes a folder (path/**), a path in it. A rule
// that names the same thing another way (an absolute path for a ~/ one) is not
// seen here, and need not be for the floor to hold: a deny wins over an allow
// or an ask in every mode and from every settings file. The check is there so
// that a charter that meant to lift the floor is told it cannot.
func (f floorRule) covers(r string, fold bool) bool {
	if f.rule == r {
		return true
	}
	rTool, rSpec, ok := ruleParts(r)
	if !ok || f.tool == "" || f.tool != rTool {
		return false
	}
	switch f.tool {
	case "Bash":
		words, closed := closing(rSpec)
		spaced := func(s string) string { return strings.Join(strings.Fields(s), " ") }
		if f.words != "" && closed == f.closed && (spaced(words) == f.words || fold && strings.EqualFold(spaced(words), f.words)) {
			return true
		}
		commands := f.matching(fold)
		if cut, _, starred := strings.Cut(words, "*"); starred {
			return f.closed && commands.MatchString(spaced(cut)+" ")
		}
		return commands.MatchString(spaced(words))
	case "Read", "Edit":
		if folder, ok := strings.CutSuffix(f.spec, "/**"); ok {
			return rSpec == folder || strings.HasPrefix(rSpec, folder+"/")
		}
		return rSpec == f.spec
	}
	return false
}

// ruleParts splits a permission rule, Tool(spec), into its two parts.
func ruleParts(rule string) (tool, spec string, ok bool) {
	tool, rest, ok := strings.Cut(rule, "(")
	if !ok || !strings.HasSuffix(rest, ")") {
		return "", "", false
	}
	return tool, strings.TrimSuffix(rest, ")"), true
}

// folderList is one list of folders a rendered file names, under its key;
// writes says it opens them to writing.
type folderList struct {
	key     string
	entries []string
	writes  bool
}

// opensNoClosedRead holds the folders a charter's own template names to the
// read floor; the built-in names none, since a session's folders come from its
// launch. The lists are permissions.additionalDirectories, each a working
// folder past the read fence; sandbox.filesystem.allowWrite, which opens a
// folder to the session's commands for writing; and
// sandbox.filesystem.allowRead, which the vendor lets reopen what a denyRead
// closes. No entry may hold the home folder, which would take the fence off
// every file of the user's, nor be, lie in, or hold a path the floor closes to
// reading; and no entry of the two that open a folder to writing,
// additionalDirectories and allowWrite, may be, lie in, or hold one of the
// project's reads (templates.Floor.Reads), which the floor closes to writes
// whole. An entry is an absolute path or one from ~, as the vendor reads a
// path setting; anything else is refused, since what it is taken from is the
// vendor's to say. An entry with a wildcard is judged as the folder above its
// first one, opened whole. A closed path is one of the floor's plain paths,
// from ~ or absolute (the floor closes the credentials folder at its real
// location, wherever the config names it, so an absolute path holds a
// charter's folder lists against it); the floor's patterns (~/**/.env) are the
// vendor's to match, and are left to it.
//
// The entry, the home folder, and each closed path are each located: as
// written, as resolved, and by identity, the folder itself and each folder
// above it on disk (located.holds), as the grants' own check does, so two
// spellings of one folder are one on a disk that does not mind the case of
// a name, and a closed folder that is a link into an opened one is found. A
// path this process may not look at is compared as written alone and
// returned, for the caller to say: the Architect's own session runs saasy
// under the floor, which closes the read floor's paths to it. Any other
// error resolving one refuses the file; none is passed over.
func opensNoClosedRead(lists []folderList, floor templates.Floor, home string) ([]string, error) {
	if !filepath.IsAbs(home) {
		return nil, fmt.Errorf("the home folder %q is not an absolute path, and the read floor is judged from it", home)
	}
	entries := 0
	for _, list := range lists {
		entries += len(list.entries)
	}
	if entries == 0 {
		return nil, nil
	}
	var unexamined []string
	locateOrSay := func(path string) (located, error) {
		at, err := locate(path)
		if errors.Is(err, fs.ErrPermission) {
			unexamined = append(unexamined, path)
			return at, nil
		}
		return at, err
	}
	h, err := locateOrSay(filepath.Clean(home))
	if err != nil {
		return nil, fmt.Errorf("the home folder %q, which the read floor is judged from, could not be resolved (%s)", home, whatStopped(err))
	}
	type closedPath struct {
		floor string
		at    located
	}
	var closed []closedPath
	for _, path := range floor.DenyRead {
		if strings.ContainsAny(path, "*?[") {
			continue
		}
		dir, ok := fromHome(path, h.written)
		if !ok {
			return nil, fmt.Errorf("the floor's read path %q is neither an absolute path nor one from ~", path)
		}
		at, err := locateOrSay(dir)
		if err != nil {
			return nil, fmt.Errorf("the floor's read path %s could not be resolved (%s), and the folders the settings name are judged against where it leads", path, whatStopped(err))
		}
		closed = append(closed, closedPath{path, at})
	}
	var reads []closedPath
	for _, path := range floor.Reads {
		at, err := locateOrSay(path)
		if err != nil {
			return nil, fmt.Errorf("the read %s could not be resolved (%s), and the folders the settings open to writing are judged against where it leads", path, whatStopped(err))
		}
		reads = append(reads, closedPath{path, at})
	}
	for _, list := range lists {
		for _, entry := range list.entries {
			dir, ok := fromHome(entry, h.written)
			if !ok {
				return nil, fmt.Errorf("the rendered settings' %s holds %q, which is neither an absolute path nor one from ~; write the folder in full", list.key, entry)
			}
			// The wildcard is looked for in the entry as written, never in the
			// home folder it is read from.
			if i := strings.IndexAny(entry, "*?["); i >= 0 {
				dir, _ = fromHome(filepath.Dir(entry[:i]+"x"), h.written)
			}
			e, err := locateOrSay(dir)
			if err != nil {
				return nil, fmt.Errorf("the rendered settings' %s holds %q, whose location could not be resolved (%s), and a folder is judged by where it leads; name one that can be", list.key, entry, whatStopped(err))
			}
			if e.holds(h) {
				return nil, fmt.Errorf("the rendered settings' %s holds %q, which holds the home folder %q: the floor's read fence would be off for every file there", list.key, entry, home)
			}
			for _, c := range closed {
				if e.holds(c.at) || c.at.holds(e) {
					return nil, fmt.Errorf("the rendered settings' %s holds %q, which opens %s, a path the floor closes to reading", list.key, entry, c.floor)
				}
			}
			for _, r := range reads {
				if list.writes && (e.holds(r.at) || r.at.holds(e)) {
					return nil, fmt.Errorf("the rendered settings' %s holds %q, which opens %s to writing, a folder the session reads alone (the project's pulls folder, or one the machine's config names in architect_reads), which the floor closes to writes", list.key, entry, r.floor)
				}
			}
		}
	}
	slices.Sort(unexamined)
	return slices.Compact(unexamined), nil
}

// fromHome is a path setting as the vendor reads one: ~ and ~/... from the
// home folder, an absolute path as it is, each clean; ok is false for
// anything else.
func fromHome(path, home string) (string, bool) {
	switch {
	case path == "~":
		return home, true
	case strings.HasPrefix(path, "~/"):
		return filepath.Join(home, path[2:]), true
	case filepath.IsAbs(path):
		return filepath.Clean(path), true
	}
	return "", false
}

// whatStopped says what stopped a path's resolution, with nothing of the
// path in it unquoted, since the path can be a template's text.
func whatStopped(err error) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	return fmt.Sprintf("%q", err.Error())
}

// located is a path as written, the location it resolves to, and what is
// there on disk, nil where nothing is.
type located struct {
	written, real string
	info          os.FileInfo
}

// locate resolves a clean absolute path: every link on its way, as far as
// it exists (realPath), and what is there. A path that is not there is no
// error; anything else that stops the resolution is, with the path located
// as written.
func locate(path string) (located, error) {
	at := located{written: path, real: path}
	real, err := realPath(path)
	if err != nil {
		return at, err
	}
	at.real = real
	info, err := os.Stat(real)
	switch {
	case err == nil:
		at.info = info
	case !errors.Is(err, fs.ErrNotExist):
		return at, err
	}
	return at, nil
}

// holds reports whether the folder a holds b, b being a or lying in it: by
// the two paths as written and as resolved, or by identity, a being b's
// resolved location or a folder above it on disk, which is what finds two
// spellings of one folder on a disk that does not mind the case of a name. A
// folder on the way that cannot be looked at is passed over: what stopped
// b's own resolution was said or refused when b was located.
func (a located) holds(b located) bool {
	for _, x := range []string{a.written, a.real} {
		for _, y := range []string{b.written, b.real} {
			if within(x, y) {
				return true
			}
		}
	}
	if a.info == nil {
		return false
	}
	for p := b.real; ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, a.info) {
			return true
		}
		if filepath.Dir(p) == p {
			return false
		}
	}
}

// object returns the member name as an object; a member that is absent or
// not an object is an error naming it.
func (o object) object(name string) (object, error) {
	raw, set := o[name]
	if !set {
		return object{}, fmt.Errorf("the rendered settings have no %q object, spelled so; the floor is written in it", name)
	}
	// The decoder's own error is not repeated: what it quotes of the file is
	// not held to a quoting of its own.
	var sub object
	if json.Unmarshal(raw, &sub) != nil {
		return nil, fmt.Errorf("the rendered settings' %q is not an object", name)
	}
	return sub, nil
}

// mustBeBool holds the member name of the object called where to the literal
// want, and returns why when it is absent or anything else.
func (o object) mustBeBool(where, name string, want bool, why string) error {
	raw, set := o[name]
	if !set || string(bytes.TrimSpace(raw)) != fmt.Sprint(want) {
		return errors.New(why)
	}
	return nil
}

// strings returns the member name of the object called where as a list of
// strings, none when it is absent; anything else there is an error.
func (o object) strings(where, name string) ([]string, error) {
	raw, set := o[name]
	if !set {
		return nil, nil
	}
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, fmt.Errorf("the rendered settings' %s.%s is null, and what the vendor makes of that is not known; leave the key out or give it a list", where, name)
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil {
		return nil, fmt.Errorf("the rendered settings' %s.%s is not a list of strings", where, name)
	}
	return list, nil
}

// noDuplicateNames walks a JSON value and refuses an object that gives one
// name twice, at any depth: a reader that keeps the last would see other
// settings than one that keeps the first, and the file is then not one
// thing to check.
func noDuplicateNames(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var walk func(path string) error
	walk = func(path string) error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				nameTok, err := dec.Token()
				if err != nil {
					return err
				}
				name, _ := nameTok.(string)
				if seen[name] {
					return fmt.Errorf("the rendered settings give %q twice in %s, and readers differ on which copy counts; write it once", name, orTop(path))
				}
				seen[name] = true
				if err := walk(path + "." + name); err != nil {
					return err
				}
			}
			_, err = dec.Token() // the closing brace
			return err
		case json.Delim('['):
			for dec.More() {
				if err := walk(path + "[]"); err != nil {
					return err
				}
			}
			_, err = dec.Token() // the closing bracket
			return err
		}
		return nil
	}
	return walk("")
}

// orTop names where in the file a name was given twice: the names on the
// way are the file's, so they are quoted.
func orTop(path string) string {
	if path == "" {
		return "the top-level object"
	}
	return fmt.Sprintf("%q", strings.TrimPrefix(path, "."))
}
