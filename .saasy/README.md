# .saasy

This folder is kept by saasy, the tool that runs this repository's Builder: an AI agent that works tickets here and opens pull requests. It is the only place in the repository that saasy writes.

- `blueprints/` is the Builder's knowledge of this repository: what exists and why, its decisions and its traps. Start at `blueprints/index.md`. The Builder keeps it current as part of its tickets, so a change to it arrives in the same pull request as the code it describes.
- The Builder's own instructions are not in this repository. saasy passes them to each session when it starts: they come from saasy itself, or from the project's charter where it has its own.
- The root `AGENTS.md` and `CLAUDE.md`, where the repository has them, are yours. saasy never creates or edits them, and hands them to the Builder as your conventions for this repository; where one disagrees with a rule of saasy's or of the project's, the rule wins. How the repository is built and tested is the root `AGENTS.md`'s section on testing, which the Builder changes only in a pull request, to keep its commands true.

## The settings saasy reads

The TOML files at this folder's top are settings saasy reads from the base commit, never from the branch it is judging, so a change to one applies from the next run after it is merged:

- `gate.toml` names what saasy's gate runs to check the Builder's work: the test commands, lint, and type-check, which files are tests, and which tests are protected. The gate holds a branch's change to it to what a later run reads, and fails a branch whose copy would refuse every later run or leave it running no command.
- `risk-areas.toml` lists the paths whose changes are read as boundary or as core when a pull request's files are rated by risk level; the judgement the lists cannot hold is in `blueprints/knowledge/architecture.md`. saasy reads it once its check is built. The file lists itself as boundary, so a change to it is read at the highest level.
- `scan-allowed.toml`, where the repository has one, is the leak scan's allow-list. The gate fails a Builder's branch that changes it: only the Chief changes it, in a pull request of the Chief's own.

## Editing these files by hand

Nothing stops you, and a change here goes through this repository's review like any other. Know what an edit does:

- The Builder reads these files as knowledge on its next run, and acts on what they say.
- saasy runs the commands `gate.toml` names to check the Builder's work. A command you add there will be run.

Project: saasyville. Its Builder, registered in the project's charter, runs this repo's tickets.
