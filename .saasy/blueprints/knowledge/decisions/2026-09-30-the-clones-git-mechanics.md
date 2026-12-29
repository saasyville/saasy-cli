---
status: revised
layer: framework
keeps-guarantee: yes
---

# How the daemon's clones and a run's checkout are made and read

*Status: revised. Point 6's lock stands beside a run's two, its ticket's and its own, in place of the Builder's. What keeps a clone, or one still being made, from the sweep of its Builder's other runs is its own run's lock.*

**Decision:**

1. In the daemon's checkout a ticket's branch stays out of `refs/heads`: a fetched branch lands under `refs/saasy/incoming/`, `Collect` marks it under `refs/saasy/verified/` only when every check passes, and `Push` sends only a verified commit, by its ID.
2. No daemon git process runs with a Builder's clone as its repository. The daemon reads the clone's HEAD and branch through the clone's `upload-pack` (`ls-remote`, `fetch`), and checks the work tree with its own git folder pointed at the clone's files and a throwaway index (`GIT_INDEX_FILE`).
3. A run's clone is made from the daemon's checkout with `git clone --no-local`, so its objects come as a pack and no object file is a hard link shared between the two.
4. The Architect's records clone is made the same way, with no hard links (`vcs.CloneNoLocal`), and what the daemon takes from it is read by object ID.
5. A repository's identity is one key, its remote's host, owner, and name with letter case folded, read as the code host's parser reads them (`vcs.RepoKey`, after `codehost.ParseRemote`), and the checkout's remote check compares keys, not spellings. The checkout's folder is the remote's last path segment (`vcs.RepoName`), so two Builders on different repositories whose remotes end in the same name stay refused.
6. A lock per repository on the machine, beside the Builder's own, is held while a run moves the repository's checkout: the base fetched and mirrored onto its branch, the prefetch in its work tree, the branch made and the clone provisioned.
7. The collect refuses a clone that holds one of the git folder's names that send git elsewhere or give commits another history, or a repository nested in it, naming the path (`ErrGitFolder`, `vcs/collect.go`), as `noRedirects` refuses one in a repository saasy syncs.

**Why:**

- The only way to write a ref into a clone from outside is a push, and `receive-pack` runs the clone's hooks and configured commands with the daemon's environment; `-c` flags do not cross a local transport. On git 2.50.1 a hardened push into a planted clone ran its `pre-receive`, `update`, `post-receive`, `post-update`, and `reference-transaction` hooks and its `core.alternateRefsCommand`, and `git status` inside a planted clone, with hooks and fsmonitor pinned off, still ran its clean filter (`TestPushingIntoACloneRunsItsHooks`, `TestPlantedCloneIsLiveWhenGitRunsInside`).
- A hard-linked object is one inode in two repositories, which would let a session rewrite an object under the daemon.
- `vcs.RepoName` alone would give `acme/api` and `other/api` one checkout, and a remote check by spelling would refuse the second Builder of one repository named two ways; the code host's side already read the proper key.
- A run moves the checkout's work tree and its refs, and only the Builder's lock held it, so two Builders on one repository would move it under each other.
- saasy's own git never takes a clone's git folder as its repository, so the path a planted git folder takes is a person's git run in a kept clone, outside any sandbox; a nested repository's own settings are closed by no list of names, hence the refusal.

**Rejected:**

- Pushing the branch into the existing clone: it runs the clone's hooks.
- Running git in the clone with pinned flags: filters and every other command the config names stay live.
- Hard-linked or `--reference` clones.
- The checkout's folder named by owner and name: every checkout would move.
- The git folder's names closed in the session alone, with no refusal at the collect.
