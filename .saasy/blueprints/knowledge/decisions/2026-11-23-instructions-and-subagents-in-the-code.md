---
status: revised
layer: finishes
---

# How the built-in instructions and a project's subagents are carried and installed

*Status: revised: point 1's version file is no longer beside the text, which is `instructions/architect.md.tmpl` and holds no rule, so that a rule's change raises no version; by `2026-12-24-saasys-rules-in-the-code`.*

**Decision:**

1. The built-in instructions' version is an integer in a TOML file beside their text (`internal/templates/tree/workspace/instructions.toml`), raised whenever the text changes, and each version's text from version 1 is kept in the binary (`workspace/instructions/<version>.md`), only to print a change.
2. The texts are rendered from stated inputs alone, the project's name and the studio's folder names from their one home in the code.
3. The studio's subagents folder is named in `internal/config/studio.go` (`StudioSubagentsDir`), held by the studio names' guard.
4. The workspace's render, and the call of the install that writes into the session's `.claude/`, are in `charter/workspace.go`; the comparison that decides a start is in `architect/launch.go`; the floor over the agent folders is in `policy/architect.go`; and the subagents' own code is a package of its own (`internal/subagent`).

**Why:**

- With stated inputs alone, a version's text is the same on every machine.
