---
status: revised
layer: framework
keeps-guarantee: yes
---

# The studio layout's folder and file names defined once in the code

*Status: revised. Point 3 no longer applies to a package's own testing details, which stand in comments beside the code, or to the test-naming rule, which has left the root file.*

**Decision:**

1. The studio's folder and file names are defined in one home in the code, `internal/config/studio.go`, every other part reading them there, and a test refuses a name spelled elsewhere (`TestNoStudioFolderIsSpelledOutsideItsHome`).
2. In this repository's `.saasy/risk-areas.toml`, `.saasy/gate.toml` and `.saasy/scan-allowed.toml` are listed under `core`, beside the file itself under `boundary`.
3. The root `AGENTS.md` holds a short testing section: the commands, the tiers, what a Builder's session cannot run, the test-naming rule, and the session's working tips. A package's own testing detail, its real-CLI tests and the rows that run on one platform, is in an `AGENTS.md` in that package's folder, which a Builder reads before it changes files there.

**Why:**

- With one home the layout can be renamed, added to, or tried in another structure in one place.
- A session then does not load what it rarely needs.
