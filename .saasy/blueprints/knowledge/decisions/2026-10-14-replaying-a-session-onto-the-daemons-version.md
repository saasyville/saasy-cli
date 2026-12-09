---
status: intact
layer: framework
keeps-guarantee: yes
---

# How a session's ticket writes are replayed onto the daemon's version, and how a conflict is kept and settled

*Status: intact.*

**Decision:**

1. Where the session's version of a ticket meets the daemon's, in the session's pull of the records folder and in the take's merge of the clone, the session's changes are replayed onto the daemon's version (`ticket.replay`), against the version at the merge base, which git holds at index stage 1 during the merge.
2. Comments: the daemon's version's first, as they are, then the session's after the two versions' longest common prefix, compared whole; that prefix is the comments' base, so they need no third version.
3. Fields: one only the session changed takes the session's value; one only the daemon's side changed keeps the daemon's; one both changed to one value is no change; one both changed to different values is a conflict. The fields only the daemon's side writes are never replayed (`daemonsOwn`), but for the clears a person's move makes, which are `Ticket.SetStatusByHand`'s.
4. `version` and `updated_at` are set as a write of the session's sets them.
5. git's own merge of the records stays binary: the records' merge is saasy's, field by field, validated, and held by the take after it.
6. In the session's pull, a field conflict leaves `tickets/` holding the daemon's version with the session's comments carried onto it, and `conflicts/` the replayed version, so that `resolve` chooses fields alone and either keep passes the take. `resolve` prints the fields that differ with both values, and holds what it keeps to the take's rule as a backstop, naming the other keep when it refuses.

**Why:**

- The result is what the session's change would have made had the session pulled first; each field is one side's, so no version nobody wrote lands.
- The replay removes the common conflict, a comment or a field change during a run's move, rather than settling it; it never loses the session's work, and it ends the silent revert of a daemon move that carried no comment.
- With the session's version kept in `tickets/`, one direction of `resolve` left the whole clone refused with no command that heals it, and the session could not see why.

**Rejected:**

- Comments merged as a log, with fields from one side guessed from two versions: every comment made during a daemon move would still conflict on fields the session never touched.
- The folder's version winning, with `resolve` guarded: the session's change lost on every conflict where the daemon commented.
