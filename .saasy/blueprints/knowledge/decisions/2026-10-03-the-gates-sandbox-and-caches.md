---
status: revised
layer: framework
keeps-guarantee: yes
---

# How the gate's commands are confined, each in a stage of its own, and where their caches live

*Status: revised. Point 2's stage for the anti-cheat run is no longer the gate's: that run is kept apart, as a call of its own that no gate makes.*

**Decision:**

1. The gate's commands run inside the enforcer a Builder session runs in, the sandbox runtime (`srt`), under a boundary built for the gate (`policy.ConfineGate`), checked by the launch's boundary check before anything runs.
2. Every gate command, test, lint, typecheck, and contract, has a stage of its own, and the anti-cheat run one more (`policy.GatePolicy`): a folder `<run>/gate/<stage>`; a fresh checkout of the verified commit in it, made from the daemon's checkout and never from the Builder's clone, open to reading and writing; caches of the stage's own under that folder, never one a session or another stage wrote; the project's module cache read-only; and a temp folder of its own.

**Why:**

- In one shared checkout a test command's code could rewrite the file the contract check reads, or a cache a later command trusts, and decide a verdict that was not its own; with a stage each, a command that runs none of the repository's code judges exactly what was committed.
- The boundary and its proofs exist and are reused whole.
- The cost, accepted, is a cold build per command.

**Rejected:**

- A boundary for the gate other than the session's: a second enforcer to prove.
- One boundary for all of a run's commands.
