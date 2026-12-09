---
status: intact
layer: finishes
---

# How the gate's JSON Schema check is built: saasy's own code, its library, and its read bounds

*Status: intact.*

**Decision:**

1. The check is saasy's own code, run in its process: each changed `.json` file under a contract path is read at the base and at the verified tip from git, and both are compiled with the JSON Schema library saasy already holds, `github.com/santhosh-tekuri/jsonschema/v6`.
2. Each read is bounded: a schema file at 1 MiB, and the schema files under the contract paths that cover a changed one, listed at one commit by `BuilderRepo.FilesAt`, at 500 (`schemaMax`, `schemaFilesMax`, `internal/gate/schema.go`).
3. `contract_allowance` was added to the ticket's schema at version 6 in place, as `approved` was.

**Why:**

- A check of the repository's own code, run from the branch, is chosen by the work it judges; the gate's own code, run from the installed binary on files read from git, is not.
- No tool compares standalone draft 2020-12 files with references across files offline from Go, and the library saasy holds exposes what the comparison needs.

**Rejected:**

- A checker program in the repository, run by `go run` as the contract command: the branch builds its own exam, through the checker, `go.mod`, or the code it imports.
- An outside tool installed on the machine: none handles these schemas offline, and each is one more install to keep.
