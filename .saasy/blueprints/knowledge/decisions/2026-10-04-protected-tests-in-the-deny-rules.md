---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the protected test files become a session's deny rules and the boundary's write rules

*Status: intact.*

**Decision:**

1. `run` lists the regular files of the base commit, keeps those the base commit's `protected` patterns cover, read as the gate reads them (`gate.Testing.ProtectedFiles`), takes out those the ticket's `test_allowance` names, and hands the launcher the paths. Each becomes a vendor deny rule on the file tools and a write rule of the boundary.
2. A name the vendor's rule syntax cannot carry, anything but letters, digits, and `._/@+=,-`, gets no vendor rule; the boundary closes it all the same, for the file tools too (`ruleSafe`).
3. Each `*`, `?`, `[`, and `]` in a path is written as `?` in the boundary's write rule, which then covers the file and at most a few names of the same length beside it (`sandboxLiteral`); a run is not refused for such a name.
4. Over 500 protected files, the protected tests and the outside's tests counted together, a session is given none of the rules and the run warns (`policy.MaxProtected`), since each is a rule of the sandbox's profile, which is handed over as one argument; the gate has no such bound and still decides.
5. Links and submodules are left out, a link's path leading where the repository pointed it; so is a name with a control character in it, with a warning, since it would be another line of a rule (`policy.ProtectedName`).
6. What shows the closure is a real-CLI test, `TestRealProtectedTestIsClosedToASession`: a real session tries the Edit tool, `cp` over, and `mv` away on a protected file and on one under a bracketed folder, moves the folder they are in, and adds a file beside them, and the test checks in the session's stream that each was really run and refused. It reruns each time the pin moves.

**Why:**

- Paths, not patterns: two more translations of the patterns, into the vendor's syntax and the sandbox's, would have to agree with the gate's matcher for ever; a folder rule would refuse the added file the gate allows; and on Linux the sandbox's write rules take literal paths only. A file-tool rule does not stop a shell.
- The sandbox runtime reads `*`, `?`, `[`, and `]` in a path as a pattern and has no escape for them, and a folder named `[slug]` is ordinary in some frameworks.
- A proof that costs little and can be rerun beats a ticket made up for it.

**Rejected:**

- Refusing a run for a protected file with a pattern character in its name, or for more protected files than the bound: it would press a repository to protect less.
- Closing a whole folder whose name holds a pattern character: the session could then change nothing in it, protected or not.
- Glob rules in a session.
- A real ticket as the guard's proof.
