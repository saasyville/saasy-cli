---
name: saasy-risk-levels
description: Rating changed files by risk level (1 to 5) in a PR summary and reporting the PR's level, or reviewing a PR as the Inspector or the Chief and grading its findings, in a project that saasy manages.
---

Apply the risk levels: rate each changed file from the table, its column where the file is (boundary, core, or elsewhere, as the repository's `.saasy/risk-areas.toml` lists them and its architecture judges them) and its row what the change does, show raw and final levels, and use the checklist for your role. A pull request's level is its highest file's; a Builder reports it with `ticket_level` before it stops. A reader grades each finding high, medium-high, medium, medium-low, or low.

Where they are depends on the session. In a Builder's run they are at the end of your prompt, after the ticket, whole, and not in your instructions; there is no file of them to open, so do not look for one. In any other session, print them with `saasy templates show risk-levels.md --project <project>`, which prints the project's own version where its charter has one.
