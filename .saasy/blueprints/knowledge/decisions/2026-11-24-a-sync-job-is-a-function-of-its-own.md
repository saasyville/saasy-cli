---
status: intact
layer: finishes
---

# A studio sync job is a function of its own, and the layout's home keeps the gotchas' two names

*Status: intact.*

**Decision:**

1. Each new sync job is a function of its own that the sync calls (`studioindex.Citations`, `studioindex.Limits`, `studioindex.Research`), so that it can be moved apart when saasy holds the studio's store itself.
2. A sync job may call the leak scan's exported readers, and changes nothing in that package.
3. The code's layout home keeps both names of the gotchas, the file `gotchas.md` and its folder `gotchas/` (`config.StudioGotchasFile`, `config.StudioGotchasDir`).

**Why:**

- A name moved into the folder would leave another project's one-file gotchas unread and misnamed.
