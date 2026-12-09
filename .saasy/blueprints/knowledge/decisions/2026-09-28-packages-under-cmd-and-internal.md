---
status: intact
layer: framework
keeps-guarantee: yes
---

# The commands under `cmd/` and the code under `internal/`, built into one binary

*Status: intact.*

**Decision:**

1. The module's commands sit under `cmd/` and its code in packages under `internal/`, and it builds one binary, `cmd/saasy`, whose subcommands select the role.

**Why:**

- One binary is the simplest to distribute, and keeps the code simple.
