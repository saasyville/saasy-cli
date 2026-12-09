---
status: intact
layer: framework
keeps-guarantee: yes
revises: [2026-10-01-the-launch-self-checks-in-the-code]
---

# How a launch's boundary check asks each SOCKS route for a host off the list and lists the credentials folder, and what each of its probes holds on

*Status: intact.*

**Decision:**

1. **What a check tries,** in place of the list in point 3 of `2026-10-01-the-launch-self-checks-in-the-code` (`SelfTest.Run`, `Policy.SelfTest`, `GatePolicy.SelfTest`). It must be refused: reading the file the launcher has just written under the config root; listing the home folder, `/Users` and Homebrew's `var` folders where they exist, each folder the machine's config denies, the runtime's temp folder, the credentials folder where it is a folder, wherever it lies, by its real location, and, for a gate stage, its run directory and the gate's folder in it; writing the run directory, opening the clone's (a gate stage's checkout's) `.git/config` for writing, and making or writing its `.git/hooks`, `.claude`, and the further folders and files closed to it; connecting to an address directly, to a port on this machine where the preset does not allow local binding, and to a Unix socket of the machine's, sending nothing; signalling the launcher; asking the sandbox's HTTP proxy for a host off the run's list; and, for a Builder session under either harness, asking each SOCKS route the environment names for that same host (`socksRefuses`, the probe `socks-off-list`). Under Codex connecting to the broker's socket must be refused too, and the probe of the SOCKS route to the model's host, which must reach the broker or nowhere (`socksRoute`), is asked beside it, as it was. A gate stage's check asks no SOCKS route, its boundary being offline. It must be able to write the run's temp folder, which must be the run's own and empty, and, for a run with a bridge, the bridge's calls folder, the answers folder beside it being closed.
2. **What a probe holds on,** in place of point 3's "operation not permitted" alone: a probe of a closed path, socket, or signal holds only where the operating system answers "operation not permitted"; the HTTP proxy's only on a 403; a SOCKS route's only on its reply to the CONNECT of SOCKS 5's status 2, "connection not allowed by ruleset", the pinned runtime's answer for a host its filter does not allow. Every other answer is open, its detail saying which.
3. **The SOCKS route's login.** Where a route's address holds a user and password, the probe offers that method alone in its greeting and logs in with them; where it holds none, it offers no login alone. A proxy that picks any other method, or refuses the greeting or the login, is open, its detail saying that this says nothing of the host, and each answer to the CONNECT says whether it came after the probe's login or with none. `socksRoute` keeps its greeting, which offers both.
4. **A variable the probe cannot read.** A SOCKS variable that is set to an address `url.Parse` refuses, or to one with no host, names a route the probe cannot ask: `socks-off-list` is open for it, its detail naming the variable and never its value, which may hold a login. "No SOCKS proxy in the environment", held, is that probe's only where none of the four variables is set. `socksRoute` passes such a variable over, as it did.

**Why:**

- The runtime gives every Builder session a SOCKS route beside its HTTP proxy, and a release that stopped holding that route to the run's list would leave a way out no other probe sees.
- The pinned runtime answers status 2 to a client that logs in with nothing, whatever the host: a probe that offered no login beside the address's could be refused for that and read the route as holding the list.
- A probe that read a variable it cannot parse as no route would hold for an environment that names a way out it never asked.
- The credentials folder outside the config root is closed by a rule of its own, which a release could drop with nothing to say so; a gate stage's check already listed it.
- Codex's probe of the route to the broker answers another question, whether the model's host is reached around the broker, and a runtime before the fix has a test seam that turns its verdict over; a probe of its own keeps the two verdicts and their seam apart.

**Rejected:**

- Holding the SOCKS probe on any refusal of the CONNECT, or of the greeting: neither says the route refused that host.
- One greeting for both probes: Codex's offers no login beside the address's, which the new probe cannot take.
- Naming an unreadable variable's value in the detail, which the launch's refusal quotes: it may hold the route's login.
