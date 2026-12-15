---
status: revised
layer: framework
keeps-guarantee: yes
---

# Where a pinned CLI lives, how its copy is checked, and what a pinned run is told

*Status: revised: point 9's tested Codex is `pin.TestedCodex`, its number written there alone; by `2026-12-15-the-tested-codex-version-in-one-place`.*

**Decision:**

1. Builder sessions run the vendor CLI version a person has chosen and pinned, not whatever the vendor's updater installed last. saasy keeps its own copy of the vendor CLI at `tools/claude/<version>/claude` under the config root, and the pin names the CLI at that place alone, by its real path, with no link in the way. The copy's folder holds nothing else, so opening it to a session opens nothing else.
2. `node`'s hash is over its program and the `libnode` library beside it.
3. The sandbox runtime is started as `node <its file>`, both named by the pin, by the launcher and by the gate.
4. What the runtime starts is `saasy start-in --dir <folder> -- <program>`, which changes into the folder and sets `PWD` to it before the program runs (`policy.StartIn`).
5. A session that reports another version than the pin's in its first message is stopped at once.
6. A run's record takes the pinned files' versions from the pin, and git alone is still asked for its own (`run.ToolVersions`).
7. The real-CLI tests run on what is installed, so they try a candidate; with `SAASY_RUNNER_PINNED=1` they run on the pinned files as a run starts them.
8. Codex is pinned as Homebrew's cask's whole package, one digest over every file in it, never as its single binary. A `codex` on the `PATH` that is not a whole package (npm's, a binary copied alone, a package missing a file) is left out of the pin, the rest pinned as on a machine with no Codex and the reason said, so a Codex Builder is refused while Claude's run.
9. The Codex version saasy is tested on and pins is 0.164.0 (`pin.TestedCodex`).

**Why:**

- The vendor CLI updated itself to a new version during one day of runs, and the launcher rests on behaviour the vendor documents thinly or not at all (which values a settings key accepts, how long a temp folder's path may be, what `--init-only` and `claude doctor` do, how a skill list reaches the model), any of which a release can change.
- The vendor's updater keeps the version its link points to, any version a session is running, and the two newest, and deletes the rest, so a version pinned in the vendor's folder goes within days; and the person's own CLI is the same install and must keep updating.
- A package manager's `node` is a small program that loads the interpreter as a library, so a hash of the program alone would miss the interpreter.
- The runtime's own first line would find `node` through the `PATH`.
- `gpt-6-astra` runs every command through Codex's code mode, whose host is the package's second binary (`bin/codex-code-mode-host`), and a `codex` copied alone ran the session but no command.
- Refusing the whole pin for a `codex` that is not a whole package would stop a Claude-only machine that happens to have npm's Codex.

**Rejected:**

- Following the vendor's updater and relying on the load proof alone: it proves the settings loaded, not that the sandbox, the temp folder, or the tool list still behave.
- Pinning with no rule for moving the pin: a pin nobody moves is an unpatched CLI.
- Pinning the file in the vendor's own versions folder, which the updater deletes; turning the updater off for the machine, which freezes the person's own CLI; the vendor CLI's deprecated npm package as saasy's copy.
- The code-mode host copied beside a lone `codex`: Codex finds it only by its fallback search, which leaves the bundled `rg` off the path, and a helper added in a later release would break it again.
- A flag to leave Codex out of the pin, which a person must know to pass.
- Codex 0.163.0, on which every probe ran: the runner would have shipped on a version already behind, its first pin move straight after.
