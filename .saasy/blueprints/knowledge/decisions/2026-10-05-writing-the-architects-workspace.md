---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the Architect's workspace and settings are written from the charter and checked

*Status: intact.*

**Decision:**

1. The floor is template data: `templates.Data.Floor` carries its lists and a settings template ranges over them, and the check still requires every entry, as written, in the rendered file, so a template that drops the range is refused and one that spells a path by hand cannot drift from the floor.
2. The installer of the Architect's skills lives in `charter` (`charter.InstallArchitectSkills`).
3. The floor resolves the folders on the way to a name and keeps the name as written. What saasy writes at a workspace name is a plain file, whatever was there; a link at a name saasy does not write itself (the charter's folder, the studio's git folder, the machine's config) is refused (`policy.ArchitectFloor`).
4. The rendered settings are read as the vendor reads them, or refused: the file must be one valid JSON value, no object may give a name twice at any depth, and every name the floor needs is looked up by its exact spelling (`policy.CheckArchitectSettings`).
5. A skill the session drafted wrong does not stop a charter command: the install's refusal is a warning in `Charter.WriteWorkspace`'s result, and `sync` pushes before it writes the workspace, as `apply` does.
6. The draft is opened once, under the workspace, by its name, and that one handle serves its removal too: the workspace opened as a root (`os.OpenRoot`), the draft under it as a plain folder (`safefs.OpenDir`), and its files read and removed through that handle.
7. A workspace file saasy may not open is named by `charter status` apart, as unreadable, printed as a note and left out of the comparison, and `clean` then reads "as far as could be read from here" (`WorkspaceState.Unreadable`).
8. saasy checks every floor path at each charter open, looking each one up and resolving the folders above it, and no other reading of them is built.
9. Every command rule saasy renders is written `Bash(<words> *)`, the vendor's documented equal of `Bash(<words>:*)`. A rule whose trailing ` *` is not its only wildcard gains a twin with no trailing wildcard, and the check reads a two-wildcard rule as the vendor does.

**Why:**

- A path spelled by hand can be spelled wrong in a way the vendor reads silently, and the check cannot tell a misspelling from an omission; a list the template ranges over has one spelling, saasy's.
- A floor that changes when a file it closes is replaced is one the settings cannot hold: resolving the name too put the studio's file on the floor while `CLAUDE.md` was still a link into the studio, and the settings written a moment later fell below it. A deny on a link's name holds the link, not what it points to.
- A check that stands in for a later reader must read as that reader reads, or refuse what the two would read differently: Go's decoder folds a name's case, lays a second member with one name over the first, and took a bracket after the object for its end, where a JavaScript reader keeps exact names and the last member and refuses trailing bytes.
- With the install's refusal an error, a bad skill stopped `charter sync` after its commit and before its push.
- `os.OpenRoot` follows a link at its own argument, so a draft folder swapped for a link to the charter's clone while a person read the diff had the applied files removed from the clone; a handle opened by name once is the only thing a race cannot move, and a path looked up twice is two things.
- A status that cannot read a file knows nothing of it, and a difference is a claim: the vendor's read fence covers `**/.claude/*.json` for every process the session starts, saasy included.
- A command under the vendor's read fence looks up folders outside the session's folders, a path under a `denyRead` entry excepted, so the floor's paths need no new reading.
- The vendor reads `Bash(<word>:*)`, for a word that names a field of the Bash tool's input, as a rule on that field; and a trailing ` *` matches the bare command only when it is the rule's only wildcard, so the git writes after `git -C *` and `git -c *` missed the bare verb.
