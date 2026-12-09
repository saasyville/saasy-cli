---
status: intact
layer: foundations
---

# Which words the code's identifiers use, and which old words it keeps

*Status: intact.*

**Decision:**

1. The code names a session's four parts `harness`, `model`, `maker`, and `server`, and `vendor` names none of them: a key or a field called `vendor` is renamed, and new identifiers use one of the four.
2. "Owner" stays in the code as the code host's word for who holds a repository (`codehost.Repo.Owner`).
3. The code keeps the name `rounds` for a ticket's count of passes at its change, counted per ticket and never reset (`Ticket.Rounds`).
4. The code keeps an old value only where it refuses it or reads it as the new one, and test data keeps its example names, which no test checks the code against.

**Why:**

- One word for one thing in one file: `vendor` meant the harness in the keys and the code while prose used it for a company, and with a second harness and other servers in view the word reads two ways.
- The four vary apart: one harness runs several makers' models, and one maker's weights are served by several servers.

**Rejected:**

- `vendor` for the maker: every old line where it means the harness would read the other way.
- `provider` for the server: it means the maker or the server depending on who says it.
