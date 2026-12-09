---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the Architect's settings are proven to load, and what of the harness's local file a start refuses

*Status: intact.*

**Decision:**

1. The proof is the one a Builder's launch makes, in shared code (`claudecode.ProveLoad`): the workspace's settings file, as the charter's commit renders it on this machine, is copied into a folder of saasy's own with a session-start hook of saasy's own that leaves a marker; the pinned harness is started on the copy with `--init-only`, in an empty folder, loading no other settings file beside it, and the marker must appear. The harness's own checker is asked about the copy, and a line naming it refuses; the checker is asked again about a copy with one deny rule broken on purpose, and must name it, or the proof refuses. No model call is made.
2. The binary carries, as a constant, the harness version its release passed the real-CLI set on (`pin.TestedClaude`), changed only when that set passes on a newer one.
3. `saasy architect` refuses to start while the workspace's local settings file, the harness's own, sets a key the floor holds to a value the floor does not allow, or lists an excluded command: each held key judged by the floor's own rule (`policy.LocalLifts`, beside `policy.CheckArchitectSettings`), the starting mode not judged.

**Why:**

- A user, project, or local settings file with one value the harness's schema rejects is rejected whole, floor and all, and saasy's own floor check reads only the floor's keys, so it cannot tell what a given version rejects elsewhere in the file.
- The proof exists, runs in about a second, and costs no model call.
- The local file outranks the shared one, so one value there lifts a key the floor holds while the comparison and the proof both pass: rule lists merge, so the floor's denies hold, but its single values do not, and an excluded command's entries merge and take commands out of the sandbox.
- The launch's `--permission-mode` outranks the starting mode.

**Rejected:**

- A warning in place of the refusal, which scrolls away under the session's screen.
- A model call that tries a denied write: the only proof that the denies hold, at a turn's cost each time.
