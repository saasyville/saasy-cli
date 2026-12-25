# Risk levels

Every changed file in a PR is rated 1 to 5 by the Builder in its summary, with a one-line reason, by how far a mistake in it reaches, not by how hard the work was: reviewers read the high levels closely and skim the rest. Rate raw, then adjust, and show both (`3→5: touches the token check`) so overrides are visible.

Each file is rated from the table: the column is where the file is, the row what the change does.

- **Boundary:** code that contains an agent's run or keeps a secret.
- **Core:** code whose mistakes corrupt state or a judgement.
- **Elsewhere:** everything else.

What is boundary and what is core in a project is its own to name, repository by repository: the paths in a repository's `.saasy/risk-areas.toml`, two lists, `boundary` and `core`, a file both name being boundary; their judgement, when a change to a file under `core` rises to boundary and what each part decides, in its architecture, `.saasy/blueprints/architecture.md`.

- **Behaviour:** what the code decides or does: decisions, writes, git, the network, permissions, the schema.
- **New pattern:** something nobody here has used; it rates as behaviour in its column, whatever the change.
- **Tests alone:** only test files change.
- **Words:** text a host, a record, a person, or a session reads or writes.
- **Other text:** docs, comments, log lines.

| What the change does | Boundary | Core | Elsewhere |
|---|---|---|---|
| Behaviour | 5 | 4 | 3 |
| New pattern | 5 | 4 | 3 |
| Tests alone | 3 | 2 | 1 |
| Words | 3 | 2 | 1 |
| Other text | 2 | 1 | 1 |

A pull request's level is its highest file's, and it picks the first read. A ticket's level is the Architect's estimate of the same at filing, and it picks the Builder: a level-N ticket goes to a Builder whose entry is at tier N or above. A pull request that comes out above its ticket's level is read at the higher one. Size never lowers a level.

## Finding severities

What a reader finds is graded by what it does, for a reader of the findings:

| Severity | Meaning |
|---|---|
| high | work lost, a secret leaked, a hold bypassed, and the like, on a path that can happen |
| medium-high | a real defect in the boundary, on a narrow path |
| medium | a real defect on a narrow path, outside the boundary |
| medium-low | a real defect whose only path is a person's own act or a hand-edited record |
| low | no wrong behaviour |

## The Inspector's checklist

Checked against the text, from a fresh session, before the Chief reads the PR. Comments; may send the ticket back; never approves.

- Every acceptance criterion on the ticket is met by a test that fails without the change, or, where no test can show it, by what the summary points to.
- The diff stays inside the ticket's scope; unrelated changes are called out.
- Each file's claimed level matches its column and its row: where the file is, boundary, core, or elsewhere, and what the change does there.
- The pull request's level is its highest file's, and one above its ticket's level is said.
- Each finding is graded high, medium-high, medium, medium-low, or low by its meaning above.
- Obvious bugs, error handling that swallows failures, style that the repo's `.saasy/blueprints/` or its own `AGENTS.md` forbids.
- Modified or deleted tests are listed and justified; protected tests carry an allowance.

## The Chief's checklist

What needs the larger design in a human's head.

- Does this belong here at all, and in this repo?
- Is the boundary right: does it change an interface, a contract, or a responsibility?
- Does it match the intent behind the spec, not only its words?
- Is the level-5 and level-4 code, the boundary's behaviour and the core's, something you would sign your name under?
