---
status: intact
layer: framework
keeps-guarantee: yes
---

# The boundary's rules described once, in `internal/policy`, with the names the clone keeps closed

*Status: intact.*

**Decision:**

1. `internal/policy` describes what a run may touch with no tool in mind (`Confinement`, made by `Confine`), and the sandbox runtime's settings and the command that starts a program under it are made from that description there alone (`SandboxRuntimeSettings`, `Runtime.Command`): a seam, behind which an enforcer of saasy's own could replace the runtime.
2. The clone keeps closed, at any depth, the names the runtime used to close under the folder it starts in: `.gitconfig`, `.gitmodules`, the shells' startup files, `.ripgreprc`, `.mcp.json`, `.vscode`, `.idea`, a nested repository's hooks and config, and the vendor's commands and agents folders. The boundary states the list itself (`policy.cloneClosed`), a nested `.claude` closed whole as the one at the top is, and the boundary check tries some of them.

**Why:**

- The folder the runtime starts in was moved out of the clone to take something away from the runtime, not from the boundary, so the list is kept as it was in force: these are what runs code, or hands out rules, for whoever opens the repository next. Whether a Builder should be able to write one is a decision of its own.

**Rejected:**

- Writing the enforcer in Go now: the most security-critical code of all, before a second platform shows what it must do.
- A switch in the config between enforcers: every combination would have to be proven safe; one boundary at a time.
- Leaving those names open because saasy never chose to close them.
