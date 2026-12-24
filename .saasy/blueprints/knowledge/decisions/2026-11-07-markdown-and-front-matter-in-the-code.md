---
status: revised
layer: framework
keeps-guarantee: yes
---

# How Markdown and front matter are read: one package over goldmark, and a strict parser of saasy's own

*Status: revised: point 6's IDs are read from the two texts of saasy's rules, the instructions holding none, and the old IDs from the table beside them; by `2026-12-24-saasys-rules-in-the-code`.*

**Decision:**

1. Front matter is read by saasy's own strict parser of plain `key: value` lines, a list field a one-line flow list, with no YAML library (`internal/studioindex/frontmatter.go`).
2. A document's structure is read through goldmark, taken as `github.com/yuin/goldmark/v2` at v2.1.16, under its MIT licence, v2 over v1.
3. One package reads Markdown, wrapping goldmark (`internal/markdown`), and a test refuses a regular expression over Markdown's syntax outside it (`TestNoRegularExpressionReadsMarkdownOutsideItsPackage`).
4. Preflight's line-pattern reads, a spec's sections and links among them, moved to the Markdown package; the spec template's `SpecSections` stays, for the spec change's ticket.
5. Filing reads a track's `track.md` status as the sync does, from the studio's last synced commit, through git, read-only.
6. saasy's built-in rule IDs are read from the current built-in instructions and the safety part through the Markdown package, and handed to the sync's rule-ID check (`charter.BuiltinRules`).

**Why:**

- goldmark is CommonMark-compliant and needs nothing but Go's standard library. No code used either line of it; v2 is the line that gets features while v1 gets fixes alone; and every v2 node holds its start position, so a refusal can name its line.
- Line patterns read a document wrongly three ways: a link inside an HTML comment taken as a placement, `__bold__` skipped where `**bold**` was read, and a table inside fenced code taken as the table. Mature tools that read a document's structure use a real parser and a strict grammar.
- A test, unlike an instruction, does not rest on a session's memory.
