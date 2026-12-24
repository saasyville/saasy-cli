---
status: intact
layer: framework
keeps-guarantee: yes
revises: [2026-11-07-markdown-and-front-matter-in-the-code, 2026-11-23-instructions-and-subagents-in-the-code]
---

# How saasy's own rules are carried: two texts, a table of who gets which, and a rule cut from its text before the render

*Status: intact.*

**Decision:**

1. saasy's own rules are in a folder of their own in the templates (`internal/templates/tree/rules/`), apart from the instructions: the safety rules' text, the default rules' text, and `roles.toml`, which says which role is given which rule and holds no rule's words. The instructions' text is `internal/templates/tree/instructions/architect.md.tmpl`; its version file and kept texts stay under `workspace/`.
2. **In place of point 6 of `2026-11-07-markdown-and-front-matter-in-the-code`:** the rules' IDs are read from the two texts of rules through the Markdown package, never from the instructions, and the old IDs from `roles.toml`; `charter.BuiltinRules` hands all of them to the sync's check.
3. The two texts and the table are parsed together (`templates.ParseRules`), at every read, and each refuses what the other lacks.
4. An ID once used stays in `roles.toml` for good, under `was` where another rule holds its words, or in `retired`.
5. A rule left out is cut from the raw text, by the lines its item starts and the next one starts on, and what is left is rendered.
6. What a charter does to the default rules is worked out in one place (`charter.defaultRulesOf`), at the render, so that the commands say of a commit what its file is written from.

**Why:**

- The roles in the texts' front matter, or in the code, would put who gets a rule in a third place, and a rule's own line would carry what its reader has no use for.
- A name a charter turned off would come to mean another rule if an ID were given out again.
- A path the layout puts in a rule cannot move where a rule begins or ends, when the cut is made before the path is there.
- The warning's limit is a constant and not a tier of the budgets: it is what another program reads, which no project sets.

**Rejected:**

- One file per rule: nineteen files to put in order, for texts read whole and together.
- A block in the template around each rule, taken out by the template engine: the IDs would then be written twice in one text, and a block with the wrong ID would leave out the wrong rule.
