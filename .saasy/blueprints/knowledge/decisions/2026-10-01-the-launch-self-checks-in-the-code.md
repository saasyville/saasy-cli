---
status: revised
layer: framework
keeps-guarantee: yes
---

# How a launch's self-checks prove its settings and its boundary, and how its sweep runs

*Status: revised: point 3's list of what a check tries gains each SOCKS route asked for a host off the list and the credentials folder, with the probes added before them, and its held answer, "operation not permitted" alone, gains the HTTP proxy's 403 and the SOCKS route's status 2; by `2026-12-02-the-launch-checks-socks-route-and-credentials-in-the-code`.*

**Decision:**

1. The run's generated settings carry a session-start hook that leaves a marker in the run directory, holding the session's ID and cleared before the session starts. Before launch the launcher runs the vendor CLI with the same settings file, the same environment, and `--init-only`, which runs the session-start hooks and exits with no model call; with no marker the run is refused with the file named (`proveSettings`). In the session the same hook fires, and a session whose marker does not appear is stopped. `TestRealLoadProofRefusesWhatTheVendorRejects` holds it.
2. Once `claude --settings <file> doctor` has named nothing in the run's settings, it is asked again about a copy of them with one deny rule broken on purpose, and must name that copy, or the launch is refused (`proveChecker`); the launch is refused too when the checker names the run's file or cannot be asked. Both calls run in an empty folder of the run's own, not in the clone. What the control does not show, a hook entry the vendor dropped or a key it stopped reading, rests on the marker and on the session's first message, checked for its permission mode, tools, MCP servers, and plugins (`checkInit`).
3. Before the vendor CLI starts, `saasy confine-check` runs once inside the sandbox, started as the session will be and with the run's own sandbox settings (`Policy.SelfTest`, and `GatePolicy.SelfTest` for a gate stage). It tries, among what the boundary must refuse: reading a file the launcher has just written under the config root; listing the home folder, `/Users`, Homebrew's `var` folders, and each folder the machine's config denies; writing the run directory, opening the clone's `.git/config` for writing, and making or writing its `.git/hooks` and `.claude`; connecting to an address directly, and to a port on this machine where the preset does not allow local binding; and asking the sandbox's proxy for a host off the run's list, which must answer 403. It must be able to write the run's temp folder. A probe counts as refused only where the operating system answers "operation not permitted"; the check gets the session's environment without the login token; and the launch is refused unless every probe asked for is reported once and held. Its probes cover the rules whose loss would be the worst and the cheapest to miss. `TestRealBoundaryCheckRefusesAWeakenedSandbox` holds it.
4. What a session or a gate command left running is stopped from inside its boundary, by saasy, when it has ended: saasy inside stops every process it is allowed to signal, its own and its parent's aside, pass after pass until a pass stops nothing new (`Proof.Sweep`, `internal/policy/sweep.go`). After a program that ended by itself, what it was still taking down is given half a second before the first pass, and the count is of what was left running; a process already ended is passed over.
5. It stops nothing unless it has shown it is confined, twice: a signal 0 to the launcher's own process, outside, must be refused, and so must a look into the home folder, each with "operation not permitted". That is tried first when saasy starts inside, before the program it wraps, and again at the sweep, where the launcher's having gone is the one thing let pass (`ProveConfined`).
6. For a session, `saasy start-in`, which the sandbox runtime starts, runs the vendor CLI as its child, waits for it, sweeps, and leaves what it did as the last line of the session's standard error (`policy.Supervise`); the calls that prove the settings go the same way. For a gate command the sweep is `saasy gate-exec`'s, the command's parent already, which reports under the gate's nonce.
7. Told to stop, saasy inside passes the signal on, once, gives the CLI most of the stop's grace to end by itself, and sweeps then; the launcher gives the process group the whole grace before it kills what is left. A session caught outside its rules is told to sweep now with SIGUSR2, and its group is killed a moment later; the gate ends a command past its limit by a signal saasy inside acts on. `TestRealProbeEveryWayOutIsRefused` and `TestRealProbeWhatAStopLeavesRunning` hold the sweep.

**Why:**

- In a headless run the vendor skips a settings file holding a value its schema rejects, whole, with no error on standard error or in the session's first message; the generated file is the run's whole policy, so a skipped one is a session with no hooks and no deny rules, and a vendor release or a preset value could do it with nothing to tell the launcher.
- The vendor may drop one malformed entry and keep the rest, which a marker cannot see, and the checker's report is text for a person, matched by a line naming the file: a checker silent about a rule known to be broken has shown nothing about the run's own file.
- The sandbox runtime gives its caller no signal that it started, and its settings format changes between releases, so a release that renamed one key would start sessions with a weaker boundary, or none, while every fast test, run on a stand-in, stays green. "Permission denied" is what a file mode or a firewall says, and a missing file or a dead network is no boundary either.
- The boundary check and the checker's control cost each launch one more start of the sandbox runtime and one more start of the vendor CLI, a cost accepted.
- The kill of the process group the launcher made does not reach a session's commands: the vendor runs each in a process group of its own and stops them only when it is itself told to stop, so a helper a command started outlived a session that ended by itself. From outside nothing reliably says which processes a session started; from inside, the sandbox's profile lets a process signal only processes in the same sandbox, and a process cannot leave its sandbox.
- With no sandbox around it, saasy inside would be allowed to signal every process of the user; at its start the launcher that started it is certainly alive, so nothing but a sandbox can refuse that signal then.
- A signal to a process that has ended is answered as delivered whoever sends it, so without passing such processes over every one on the machine would be counted.
- A test suite that starts a server and forgets it is the likeliest leftover of all, so the gate gets the same sweep.

**Rejected:**

- The in-session check alone: between the session's start and the launcher noticing, a session with no policy could run read-only commands unsandboxed.
- Holding the ticket back in streaming-input mode until the proof arrives: a different launch shape, none of it verified, meant as the fallback if `--init-only` did not behave as documented.
- Relying on the real-CLI tests and the pin alone: they prove the shipped settings load today, not under a later version or another preset, and a proof at launch rests on nobody remembering to rerun a suite.
- Parsing the sandbox runtime's version in place of testing what it does: a version says what should happen.
- Matching the checker's control on the broken rule's text: one more thing the vendor can reword.
- A sweep from outside by a mark in the environment: macOS does not show another process's environment to an unprivileged caller, so a leftover that is a shell script or one of the system's programs would never be found, and neither would a process started with the mark taken out.
- Following every process a session starts while it runs: a much larger mechanism with races of its own.
