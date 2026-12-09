---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the branch check reads a branch for a path in an agent folder

*Status: intact.*

**Decision:**

1. The check reads each commit of the branch against its first parent, a merge too, and the branch's tip against its base, as a whole (`BuilderRepo.agentPaths`, `internal/vcs/collect.go`); a path with a part that is an agent folder's name, in any letter case, that either reading shows refuses the branch.

**Why:**

- A merge made with git's plumbing whose first parent is an older commit the base reaches hides a path from a reading of each commit against its first parent; the whole branch against its base alone misses a path added and taken out again.
