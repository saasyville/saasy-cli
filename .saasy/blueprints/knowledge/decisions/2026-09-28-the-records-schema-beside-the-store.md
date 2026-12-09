---
status: intact
layer: framework
keeps-guarantee: yes
---

# The records' JSON Schema lives beside the store code, checked at every write and every index rebuild, older versions migrated on read

*Status: intact.*

**Decision:**

1. The records' JSON Schema lives in this repository beside the store code (`internal/ticket/schema/`), and every ticket and run record carries its `schema_version`.
2. A write is validated before the file is written, and a record that fails is not written (`Store.WriteTicket`, `Store.WriteRun`).
3. An index rebuild validates every file again, and flags and skips an invalid one (`Store.Scan`, `Index.Rebuild`).
4. A record of an older schema version is migrated when it is read.

**Why:**

- Validating in the writer and again at a rebuild covers both the command path and a record edited by hand.

**Rejected:**

- A schema-less format.
