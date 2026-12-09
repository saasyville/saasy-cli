---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the charter, the studio, and the records are read and synced in the code

*Status: intact.*

**Decision:**

1. Before any other git call in a repository saasy syncs, the charter's clone, the studio, or the records, saasy lists the repository's own config with git's parser and refuses the command when it holds a key not on a short list: the keys git writes for a new repository and for a clone, which branch of origin a branch follows, and a person's `user.name` and `user.email`. The origin's URL must be the remote this machine's config names for it, and a `.git` that is a link or a file is refused (`vcs.Repo.CheckOwnConfig`). The check is made before every git call, not once per command, in all three. These checks, and those of points 2, 3, and 8, are a second line of defence, not the first.
2. Each of the three is fetched from and pushed to the URL the machine's config names, written out in the call, and never to the name `origin`; a repository that names a remote in git's older files (`remotes/`, `branches/`), or holds a `commondir`, a grafts, or a shallow file, is refused (`noRedirects`).
3. None of the three may hold a repository inside it: one in the index refuses the command, one on origin's branch is not pulled, and a folder with a git folder of its own is not committed.
4. Which commit a charter's origin is on is asked of the remote itself, outside any clone, and "level with origin" is that ID's equality with the clone's commit ID. Every object read of a charter, the commit, each tree, and each file, is hashed and held to its ID, and a commit or a tree that git and a looser reader would read differently is refused.
5. `charter init` rewrites the machine's config last, after the charter is committed and pushed, and each of its steps looks at what is there before it acts.
6. The keys that moved into the charter are read by one function (`config.load`): every command refuses a `ticket_prefix` or a `builders` table under a project, and only `charter init` reads them (`config.ReadForInit`). A key written with anything but lower-case letters, digits, underscores, and dashes is refused in both files (`config.CheckKeyCase`).
7. A git call that belongs to no repository, the question to origin and a clone, runs in an empty folder made for it, with git's search for a repository stopped at that folder's parent (`GIT_CEILING_DIRECTORIES`).
8. A held repository's git folder holds only folders and plain files of one name: a symbolic link, a hard link, or anything else there refuses the command, but that an object's file and a file of `objects/info` or `objects/pack` may have more names than one. The whole folder is walked before every git call: none of the files point 2 names and no `alternates` file; `HEAD` names a branch or holds a commit, and a symbolic ref names a ref, each by a plain name. No git call in such a repository starts a gc.
9. A sync pushes the commit it read or made by its ID, and a branch that has left it is refused. Its refusal to push commits it did not make lists every path that differs and shows every changed line of `charter.toml` whole, a character that draws nothing written as its number.
10. Left open: what a clone's git folder can still do to a git command a person types there by hand, and to the studio's and the records' own content; and that the commits between origin's and the one `--earlier` names are shown by their subjects, their content only as the difference from end to end.

**Why:**

- `git status`, `git add`, and a fast-forward all run a filter the repository's own config names, and git has no switch for the repository's own file. A list of the keys that are dangerous would have to be kept complete against a git that gains keys with every release; a list of the keys expected is short and complete by construction.
- The Architect's session files tickets, so the records' folder, its git folder included, can never be closed to it, and the same holds for the studio; for those two the check is the only guard there can be, and the records are synced by every run, outside any sandbox, for as long as the run lasts.
- With the config's remote taken out and a file under `remotes/` in its place, a fetch and a push by the name `origin` went to a URL the config never named: a session with no network writes there, and a person's next command would push it to an address of the session's choosing.
- With a repository inside one of the three, in the index, `git add -A` and a merge that meets a conflict start git inside that folder under its own config.
- A replace ref and an object overwritten under its name, a grafts file, and a ref for origin's branch that a fetch does not correct each bent what git answered; with the ID from origin and the bytes held to it, what a run reads is what origin holds, whatever the clone's git folder says.
- A failure at any step of `charter init` then leaves the config holding what the charter is written from, so the command can be run again.
- The decoder matches a key to a field under Unicode's case folding, and what asks whether the file holds a key asks by the name as saasy spells it, so a moved key or a limit of zero written another way was read and not seen.
- git honours a ceiling only above the folder it starts in, so a ceiling at the folder itself let a repository above the temporary folder give its config, and so its rewriting of URLs, to the question to origin.
- Through a link at `index` or at a ref's log a plain sync wrote a file outside the clone, and a hard link there is a plain file to anything that asks its kind; the files git writes in place are no list worth keeping, so the rule is on the folder. `HEAD` naming a path made a commit create a file four folders up; a gc a commit started wrote over a file outside the clone after the command had returned; an `alternates` file had another repository's commit read and pushed as this one's. An object file may have several names because git never writes into one that exists, and a clone of a folder shares its objects with it by hard links.
- A push that asked the branch again which commit to send pushed a ref moved between the commit and the push; and a bound on what the refusal shows put a change out of sight of the person asked to allow it.
- Costs, accepted: the tests that reach Builders through a command need git and carry the `integration` tag, so `make test` does not run them; and nothing packs a held repository, saasy's calls starting no gc there, so its loose objects grow until something packs it on purpose.

**Rejected:**

- A list of dangerous keys; relying on the sandbox's rules alone for the charter.
- The check for the charter only.
- Putting a tool's own key on the allowed list before one has shown up.
- Taking origin's commit from the ref a fetch writes in the clone, and "ahead" from git's count.
- A fresh clone of the charter for every run: asking origin for the ID and hashing what is read gives the same with one small request.
- `git fsck` in place of hashing what is read: it checks the whole store, where what matters is that the bytes handed to the parser are the ones the ID names.
- A bound on what the refusal shows, with a count of what was left out: the person allows the push on what is shown.
