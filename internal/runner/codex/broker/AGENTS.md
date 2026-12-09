# Testing internal/runner/codex/broker

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- The broker's tests take about a second, the row of a body past 64 MiB the longest.
- In a session, the bound socket's half of `TestTheBrokerTakesOnlyTheRunsRuntime` logs and returns (`.saasy/blueprints/knowledge/gotchas.md`); its other half runs.
- The peer check is kept by platform (`peer_darwin.go`, `peer_linux.go`): `make vet-linux` builds the Linux half on any machine.
