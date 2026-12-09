---
status: intact
layer: finishes
---

# How the mirror's push holds its tokens, its host, and its commit

*Status: intact.*

**Decision:**

1. The command that publishes starts git with each App's token in git's header, set through git's configuration environment and never on a command line, each token going to its own repository's calls alone, and it redacts what git and the host say.
2. It learns the host of the Builder's repository from the charter's file on disk before the one read of its secrets, then holds that to the committed charter, and goes no further where the two differ.
3. The publishing App's key is read under a name of its own, `SAASY_GITHUB_PUBLISHER_KEY` or the file `SAASY_GITHUB_PUBLISHER_KEY_FILE` names, wired through every list that keeps secrets from a run (`run.EnvNames`).
4. A publication's commit is written from the merge's bytes and modes into the staging copy's own objects, never laid over a working tree (`internal/vcs/mirror.go`).

**Why:**

- The charter is opened through git, which would inherit the keys, so the host is learned before the secrets are read and is held to the commit after.
- With the commit written into the copy's objects, no filter, ignore rule, or index stands between the merge and the public tree.
