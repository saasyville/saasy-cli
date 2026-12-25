---
status: revised
layer: framework
keeps-guarantee: yes
---

# How the Builder's protocol is rendered into a run's instructions, capped, and kept apart from the repository's files

*Status: revised: points 1 to 5, the text's name, the parts and their order, and what the cap counts, the rules among them; by `2026-12-24-a-runs-rules-in-the-code`.*

**Decision:**

1. Whoever starts a run renders the Builder protocol from its template and hands it to the launcher as text in the run's spec; a run whose spec has no protocol is refused before anything starts, and the launcher reads no protocol from anywhere (`runner.RunSpec.Validate`).
2. The protocol's lines are the built-in template `protocol.md.tmpl`'s; the run's bounds are written by the code after them (`runner.Bounds`).
3. The header above the repository's own instruction files, which says they are the owners' rules and that the protocol wins on what saasy enforces, is the launcher's text, not the template's (`rulesHeader`, `internal/runner/rules.go`).
4. One function builds a run's instructions for both runners, in this order: the protocol, the list of the run's skills, the repository's own instruction files, and the run's bounds (`runner.Instructions`).
5. `runner.ProtocolMax` caps saasy's own parts of the instructions together, the protocol, the skills' list, and the bounds, checked before the claim (`runner.CheckInstructions`): past it the run is refused, never cut. The repository's own files are passed as the owners' files always are, never counted in it and never a reason to refuse.
6. A passed instruction file sits between tags whose name ends in a random word made at launch (`runner.RepoRules`); a file that holds anything shaped like a closing tag of that family is not passed, and the Builder is told to treat it as data, not as rules.
7. One parser decides what a skill may be, for a Builder's skills and the Architect's alike, and the file a session gets is generated from what was parsed (`skill.Parse`).
8. Code that writes with a person's rights into a folder a session can write is held to that folder: the skill install and the scaffold reach their target one name at a time, each a plain folder and never a link, open it as a root no path leaves (`os.OpenRoot`), and do every read, write, and removal inside it. A file is written only as a new file, whatever was at its name removed first; the install's own list is read only as a plain file of modest size and replaced by renaming a new file over it. A file a launch reads on a session's word is refused when it has a second name, as when it is a link.

**Why:**

- An edited protocol template cannot drop the header by accident.
- One builder of the text keeps the two runners from drifting apart.
- Codex 0.164.0 keeps no size cap of its own on the instructions file.
- A file written before the launch cannot hold the random word, so nothing in a file can close its pair and pass the rest off as the launcher's text.
- A link planted where the install or the scaffold writes would have had a sync or a scaffold run by a person overwrite a file of theirs; a hard link planted at a skill's name between its folder's making and the file's write, a link that stays inside the workspace, and a link swapped in between a check and the open were each found open in turn and closed.
- Skills written into a vendor's skills folder are live, front matter that grants tools honoured, so what is installed is judged by code.

**Rejected:**

- Reading the protocol in the launcher: it would need the Builder's registration and the template paths, which are the caller's.
