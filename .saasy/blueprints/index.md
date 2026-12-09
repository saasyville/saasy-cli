# saasy-cli blueprints

Code-specific knowledge of this repository, kept by its Builder. The project's design, its decisions about what saasy does, its plans, and its specs live in the project's studio, under its `blueprints/`; this folder holds what is in this tree, and this repository's own decisions about how its code is built. Open these files by path: `.saasy/` is hidden and search tools skip it.

## Files

What the gate runs is `.saasy/gate.toml`, and the paths whose changes are boundary or core `.saasy/risk-areas.toml`: settings saasy reads from the base commit, which `.saasy/README.md` describes. How to build, run each test tier, lint, and typecheck is the root `AGENTS.md`'s section on testing, with a package's own detail in that package's `AGENTS.md`.

- `knowledge/architecture.md`: what exists at the current commit, what is a placeholder, the packages and the import rules kept by hand, the three repos of a project and who touches them, what a run leaves on disk, the conventions a newcomer breaks, and the judgement the risk areas' lists cannot hold (the risk levels' columns).
- `knowledge/contracts.md`: no repo imports Go from here; the file shapes other repos and machines depend on (records schema, charter layout, `.saasy/`, the gate's settings, the bridge tools), and what this repo needs from the machine and the network (git, GitHub's API, the pinned tools).
- `knowledge/gotchas.md`: verified traps, each with the date and the test that holds it. Read before touching `vcs`, `safefs`, `bridge`, `gate`, `charter`, or the runner.
- `knowledge/decisions/index.md`: this repository's own decision log, its inside decisions about how its code is built, one file per decision named by its date and a short name.

## Reading order for a ticket

1. This index, then the root `AGENTS.md`'s section on testing, and a package's own `AGENTS.md` before you change its files.
2. `knowledge/architecture.md` for any ticket that adds a package, a command, or an import between packages.
3. `knowledge/gotchas.md` for any ticket under the packages it names.
4. `knowledge/contracts.md` for any ticket that changes a file shape another repo reads.
5. The studio files the ticket's Inputs table names, and nothing else there.

## Keeping it

- Size budget: this file under 100 lines (`budgets.toml`, enforced by the size-budget hook in a session); the files under `knowledge/` match no tier of the budgets until this folder moves into the studio's new layout, and are kept under 400 lines by hand.
- These files are published with the code: they name no ticket, spec, decision, stop, step, or pull request of the project, and none of the charter's private words. A fact keeps its date and its reason in its own words, never the ticket that made it.
- The files under `knowledge/` carry no hand-kept date: git keeps when each changed. A decision carries its date in its name instead, and changes only by its status line.
- A gotcha is verified or it is a ticket. Architecture says what is, not what should be. A decision of this repo alone goes under `knowledge/decisions/`; one that touches another repo goes to the Architect by note.
