---
status: intact
layer: framework
keeps-guarantee: yes
---

# Which interface types the code has, and which it does not

*Status: intact.*

**Decision:**

1. The swappable parts are interface types, `runner.Runner` and `codehost.Host`.
2. There is no `Role` interface, and no struct or interface every role shares. A role is a name and the kinds it takes, in one list the roster's check reads (`config.RoleKinds`), and each role's work stays in its own packages and types: the Builder's in `run` (`run.Driver`), `vcs` (`BuilderRepo`), and `config.Builder`; the Architect's in `architect`, `charter.Architect`, and `policy`.
3. A roster entry is a value with its key, read from the roster and checked when it loads. What the roles share is one row type, which every role's record gives and the tally takes; what they share in behaviour, the boundary, the record's write, and the secret scan, stays functions.
4. A role interface, if one is ever earned, is found by a later backend with real callers. A UI or backend takes its role types from the records' JSON Schema.
5. Temporal stays out.
6. The code's other Go interface types, about twenty, most of them helpers or test seams such as `run.Gater`, `studio.pusher`, and `ticket.execer`, are this repository's own to shape; a place made for swapping implementations gets its Go interface type at its second implementation.

**Why:**

- A Builder is never swapped for an Inspector, so each method of a `Role` interface would have one caller.

**Rejected:**

- A `Role` interface over every role.
