---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the daemon starts its children, tells a failure's cause, stops a dead run, and reaches the code host

*Status: intact.*

**Decision:**

1. Every child the daemon starts is started from the program file it read at its own start, by that file's real path (`daemon.Program`).
2. Whether a failure is the work's own is read from the run's record, by its stage and by the vendor's structured fields, which the code keeps as fields of their own (`runner.RunResult`'s `Outcome` and `Failed` from the result's `subtype` and `is_error`, `TerminalReason`, `APIErrorStatus`, and the assistant line's `error` as `APIError`), never from text.
3. A dead run's session group is stopped after the command line of the group's leader, the sandbox runtime's process, names the run, `--session-id` and the run's ID (`sessionWhy`, `internal/daemon/dead.go`).
4. The task's `backlog` status was written into the records' schema in place, in the task's schema and in `ticket.StatusesFor`, every machine updated together; a task written before it has no backlog and needs no migration.
5. The push and the fetch of a Builder's repository carry the credential in a header set through git's configuration environment (`GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_<n>`, `GIT_CONFIG_VALUE_<n>`), on no command line and in no file.
6. The charter's caps on a Builder's limits take no new path, since the daemon reads the charter already.

**Why:**

- A `make install` while the daemon serves changes the file, and a daemon that started from one program must not start children from another it has not read: the vendor CLI's pin's reasoning, applied to saasy's own program.
- The vendor's result message carries the fields that tell a failure that is not the work's from one that is, and a fresh session on a failure the work caused repeats it at a session's price.
- A process group's ID is not reused while a member lives, and a leader's command line names the run, so the kill reaches the session and nothing else.
- The header through `GIT_CONFIG_COUNT` is git's own documented way to configure a call with no file and no flag.
