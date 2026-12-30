# Decisions

Append-only. One file per entry, named by the day it was made and a short name, such as `2026-01-31-the-first-choice.md`, never by a number; each states the decision, the reason, and what was rejected. Past entries change only by their status line.

| File | Title | Date | Status |
|---|---|---|---|
| `2026-09-28-packages-under-cmd-and-internal.md` | The commands under `cmd/` and the code under `internal/`, built into one binary | 2026-09-28 | intact |
| `2026-09-28-the-records-schema-beside-the-store.md` | The records' JSON Schema lives beside the store code, checked at every write and every index rebuild, older versions migrated on read | 2026-09-28 | intact |
| `2026-09-29-built-in-templates-and-skills-in-the-binary.md` | How the built-in templates and skills are carried in the binary, read, and checked | 2026-09-29 | intact |
| `2026-09-29-the-claude-builders-command-line.md` | How a Claude Code Builder's session is started: its flags, its guard hook, and its environment | 2026-09-29 | intact |
| `2026-09-30-the-clones-git-mechanics.md` | How the daemon's clones and a run's checkout are made and read | 2026-09-30 | revised |
| `2026-09-30-the-run-paths-mechanics.md` | How a run's path is held together in the code | 2026-09-30 | revised |
| `2026-10-01-one-policy-package.md` | The boundary's rules described once, in `internal/policy`, with the names the clone keeps closed | 2026-10-01 | intact |
| `2026-10-01-pinned-cli-paths.md` | Where a pinned CLI lives, how its copy is checked, and what a pinned run is told | 2026-10-01 | revised |
| `2026-10-01-the-launch-self-checks-in-the-code.md` | How a launch's self-checks prove its settings and its boundary, and how its sweep runs | 2026-10-01 | revised |
| `2026-10-02-rendering-the-builder-protocol.md` | How the Builder's protocol is rendered into a run's instructions, capped, and kept apart from the repository's files | 2026-10-02 | revised |
| `2026-10-02-the-bridges-call-files.md` | How a bridge call is written, signed, and read | 2026-10-02 | intact |
| `2026-10-03-the-gates-sandbox-and-caches.md` | How the gate's commands are confined, each in a stage of its own, and where their caches live | 2026-10-03 | revised |
| `2026-10-04-locks-and-leases-on-the-records.md` | How writes to the records are serialised by one lock per project | 2026-10-04 | intact |
| `2026-10-04-protected-tests-in-the-deny-rules.md` | How the protected test files become a session's deny rules and the boundary's write rules | 2026-10-04 | intact |
| `2026-10-04-the-command-guards-parser.md` | How the command guard parses a command, and how a hook's fingerprint is computed for Codex | 2026-10-04 | intact |
| `2026-10-05-reading-the-charter-in-the-code.md` | How the charter, the studio, and the records are read and synced in the code | 2026-10-05 | intact |
| `2026-10-05-writing-the-architects-workspace.md` | How the Architect's workspace and settings are written from the charter and checked | 2026-10-05 | intact |
| `2026-10-07-the-daemons-mechanics.md` | How the daemon starts its children, tells a failure's cause, stops a dead run, and reaches the code host | 2026-10-07 | intact |
| `2026-10-14-branch-runs-in-the-code.md` | How a run from a ticket's branch is carried in the code | 2026-10-14 | revised |
| `2026-10-14-replaying-a-session-onto-the-daemons-version.md` | How a session's ticket writes are replayed onto the daemon's version, and how a conflict is kept and settled | 2026-10-14 | intact |
| `2026-10-14-the-takes-merge-and-the-virtual-base.md` | How the take merges two versions of a ticket, and the virtual base it compares them against | 2026-10-14 | intact |
| `2026-10-19-the-layouts-names-in-one-place.md` | The studio layout's folder and file names defined once in the code | 2026-10-19 | revised |
| `2026-10-20-codex-launch-and-broker-code.md` | How a Codex run's broker holds its certificate, counts and prices its turns, records its refusals, and answers Codex | 2026-10-20 | intact |
| `2026-10-20-the-agent-folder-branch-check-reads.md` | How the branch check reads a branch for a path in an agent folder | 2026-10-20 | intact |
| `2026-10-22-names-in-the-code.md` | Which words the code's identifiers use, and which old words it keeps | 2026-10-22 | intact |
| `2026-10-22-the-architects-settings-proof-in-the-code.md` | How the Architect's settings are proven to load, and what of the harness's local file a start refuses | 2026-10-22 | intact |
| `2026-10-24-sealing-the-credentials-folder.md` | How the credentials folder is sealed, locked, and cleared of saasy's own leftovers | 2026-10-24 | intact |
| `2026-10-25-the-codes-interfaces.md` | Which interface types the code has, and which it does not | 2026-10-25 | intact |
| `2026-10-27-the-run-index-and-its-migrations.md` | How the records are migrated, and how the index is versioned, built, and given its views | 2026-10-27 | revised |
| `2026-10-30-shadow-runs-in-the-code.md` | How a shadow run is kept apart from its real run, judged, fingerprinted, and held to the account's usage | 2026-10-30 | revised |
| `2026-11-07-markdown-and-front-matter-in-the-code.md` | How Markdown and front matter are read: one package over goldmark, and a strict parser of saasy's own | 2026-11-07 | revised |
| `2026-11-07-one-fingerprint-function.md` | One function computes a living spec statement's fingerprint | 2026-11-07 | intact |
| `2026-11-07-the-public-lines-one-check.md` | The public line's rule is held in one check, which the records' schema mirrors | 2026-11-07 | intact |
| `2026-11-10-the-mirrors-push-in-the-code.md` | How the mirror's push holds its tokens, its host, and its commit | 2026-11-10 | intact |
| `2026-11-13-the-accounts-folders-mechanics.md` | How the accounts' folders are made, held to their kinds, locked, and signed out of | 2026-11-13 | intact |
| `2026-11-23-instructions-and-subagents-in-the-code.md` | How the built-in instructions and a project's subagents are carried and installed | 2026-11-23 | revised |
| `2026-11-23-the-json-schema-checks-code.md` | How the gate's JSON Schema check is built: saasy's own code, its library, and its read bounds | 2026-11-23 | intact |
| `2026-11-24-a-sync-job-is-a-function-of-its-own.md` | A studio sync job is a function of its own, and the layout's home keeps the gotchas' two names | 2026-11-24 | intact |
| `2026-12-02-the-launch-checks-socks-route-and-credentials-in-the-code.md` | How a launch's boundary check asks each SOCKS route for a host off the list and lists the credentials folder, and what each of its probes holds on | 2026-12-02 | intact |
| `2026-12-15-the-tested-codex-version-in-one-place.md` | The Codex version saasy is tested on is written in one place, the pin's constant | 2026-12-15 | intact |
| `2026-12-19-the-readers-summary-counted-in-go.md` | The readers' summary is counted in Go over the studio's rows, and a reader's name the table lacks is named | 2026-12-19 | revised |
| `2026-12-20-the-builders-summary-counted-in-go.md` | The Builders' summary is counted in Go over the index's views' rows and the studio's tables, and the tally loads nothing into the index's connection | 2026-12-20 | intact |
| `2026-12-21-gate-returns-in-the-views-the-tiers-in-go.md` | A build's gate returns are carried by the index's views as lists of failed checks, and the tally judges the further tiers in Go | 2026-12-21 | intact |
| `2026-12-24-a-runs-rules-in-the-code.md` | How a Builder's run is given its rules: apart from its instructions, read once, and joined in one place | 2026-12-24 | intact |
| `2026-12-24-saasys-rules-in-the-code.md` | How saasy's own rules are carried: two texts, a table of who gets which, and a rule cut from its text before the render | 2026-12-24 | intact |
