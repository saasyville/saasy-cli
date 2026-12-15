---
status: intact
layer: framework
keeps-guarantee: yes
revises: [2026-10-01-pinned-cli-paths]
---

# The Codex version saasy is tested on is written in one place, the pin's constant

*Status: intact.*

**Decision:**

1. **In place of point 9 of `2026-10-01-pinned-cli-paths`:** the Codex version saasy is tested on and pins is `pin.TestedCodex`, and no decision of this log names its number. A move of the tested version changes the constant, the pin's tests of the tested versions, and the comments and the `knowledge/` files that say what that version does, and no decision.

**Why:**

- Point 9 named the number, which went untrue at the first move of the tested version, and a decision changes only by its status line, so each move would have needed a decision of its own.
- The vendor CLI's tested version is kept so already: `pin.TestedClaude` is the one place its number is written.

**Rejected:**

- A decision at each move naming the new version: a log of version numbers, each untrue at the next move.
