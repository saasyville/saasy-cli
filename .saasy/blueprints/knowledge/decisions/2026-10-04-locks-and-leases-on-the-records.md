---
status: intact
layer: framework
keeps-guarantee: yes
---

# How writes to the records are serialised by one lock per project

*Status: intact.*

**Decision:**

1. Every write to a project's records takes a lock, `projects/<project>/records.lock` (`config.Paths.RecordsLock`), held for one write: read the file, change it, index it, commit it, push it.
2. A write waits up to two minutes for the lock and then refuses, having written nothing.

**Why:**

- A run, its broker, and a `saasy ticket` command in another terminal write the same repository; two commits at once fail on git's own lock, and a run would be recorded `failed` for it after its session was paid for.
- One commit per transition needs it to hold when a second terminal is in use, as the Architect's session and a run work side by side.

**Rejected:**

- Leaving the records unlocked until the daemon: the Architect's commands and a run already write side by side.
