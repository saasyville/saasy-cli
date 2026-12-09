---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the command guard parses a command, and how a hook's fingerprint is computed for Codex

*Status: intact.*

**Decision:**

1. The guard reads a command the way a shell splits it (`readShell`, `internal/hook/shell.go`): a separator counts only outside quotes, so a quoted commit message may span lines; a here-document's lines are text, and its text counts for the trailer; a command inside `$(...)` or backquotes, behind `{`, `!`, `if`, `then`, `do` and their kin, after a redirection, or under a quoted name is judged like any other.
2. Where a shell's reading and a simpler one differ, the reader takes the one that finds more commands: a here-document's text is searched for substitutions when its closing word is not quoted, a `case` pattern's bracket does not end a substitution, and arithmetic is still read as commands.
3. What it cannot follow is refused with that reason: a quote, a substitution, or a here-document never closed, substitutions nested past 16, a command over 1 MiB (`maxNesting`, `maxCommandBytes`). A shell would read an unclosed here-document to the end of the text, and the guard does not.
4. Reading a command costs a pass or two over it, whatever it holds: the hook has ten seconds.
5. Under Codex, saasy computes each of its hooks' fingerprints as Codex does and writes it into the run's config as the hook's `trusted_hash`, closed to writes inside the boundary, so a session can neither add a hook nor trust one (`hookEntry.trustHash`, `internal/runner/codex/home.go`).
6. A Codex release that changes the fingerprint's form leaves the hooks untrusted, the session-start marker missing, and launches refused until saasy follows; the real-CLI test before every Codex upgrade catches it first.

**Why:**

- The guard is there to name a command it knows is wrong: one it wrongly finds costs a Builder a rewording, one it misses costs the reason. Commits were lost to a simpler reading, the vendor's own commit form, a message from a here-document inside `$(...)`, among the refused.
- A `<<` misread as a here-document would swallow every line after it.
- Only the hooks saasy wrote run, each pinned by its fingerprint, and the session can change neither; the marker turns a trust that did not take into a refused run rather than a run without its guards.
