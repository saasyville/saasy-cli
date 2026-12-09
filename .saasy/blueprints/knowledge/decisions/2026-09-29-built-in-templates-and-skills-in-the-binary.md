---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the built-in templates and skills are carried in the binary, read, and checked

*Status: intact.*

**Decision:**

1. The templates carry a `.tmpl` suffix (`workspace/AGENTS.md.tmpl`), so nothing in the templates tree is picked up as live instructions.
2. The path of the run's budgets is added to the size-budget hook's command, quoted, by the code that pins the binary's path (`parseHooks`, `internal/policy/claude.go`).
3. A charter's overrides are read once, when the charter is opened, into one `templates.Set` that every reader takes a template from, so a command cannot see an override of one commit and a `charter.toml` of another. Each override costs one object read, held to its ID as `charter.toml` is, and a charter with none costs nothing.
4. A run record names where the budgets and the ticket template came from in optional fields beside the review levels' (`RunSources.BudgetsFrom`, `RunSources.TicketFrom`), with no new schema version; a record from before says `override` where these say `charter`.
5. The commands over templates are a package of their own, `internal/templatescmd`, since they open the charter and the charter reads the template library to check an override.
6. The Architect's built-in skills reach the workspace through a folder made for the call, written from the binary and removed after it, so that `skill.Install` reads them as it reads the studio's (`charter.InstallArchitectSkills`).
7. An override is held to the launch's own code, with the run's own data: `policy.CheckForLaunch` runs a preset and the hooks through the launch's steps against stand-in paths, and builds the boundary with `Confine` on the same stand-in policy, a path written out in full judged against this machine's own home folder and config root. The list of reserved variables lives in `policy` for it (`policy.ReservedEnv`), and the runner keeps its name (`runner.ReservedEnv`).

**Why:**

- One commit per command is the rule for `charter.toml`, and an override is a rule of the same standing; a run made from one commit knows nothing of a later one, which is right.
- `skill.Load` reads folders, so that what a session is given is what a folder on disk held; writing the built-ins to a folder keeps the one parser and the one rule.
- The check exists so that a charter that passes it cannot fail a run. Holding a file to the launch's own code, rather than to a second description of what the launch wants, keeps the two from drifting apart.
- A path written out in full is the one place the stand-ins differ from the launch, so the machine's own home folder and root are used for it, and a charter shared between machines is judged on each against that machine's.
