---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the accounts' folders are made, held to their kinds, locked, and signed out of

*Status: intact.*

**Decision:**

1. A subscription account's folder's entries are held to their kinds before every launch, refused there, and after every run, held there: the login, lock, and state files plain files; `backups`, `projects`, `session-env`, `sessions`, and `shell-snapshots` folders; the vendor's own temporary files beside the login's names plain files; and a link, a name holding any of the sandbox's pattern characters (`*?[]`), or anything else is none of these.
2. The renewal's two locks, `.oauth_refresh.lock` and `.storage-write.lock`, are each held to a plain file or a folder with nothing in it, never a link, its emptiness read from its names alone without following a link.
3. saasy makes `projects/` and `session-env/` at 0700, outside the boundary, before a launch where they are missing (`prepareLoginFolder`).
4. The load proof runs every call, the `--init-only` start and both `doctor` calls, on a new, empty config folder of the run's own, never on the account's folder, which the session alone runs on.
5. An account's lock beside its folder is named `<account>.saasy-lock` (`config.LoginLockSuffix`), not `<account>.lock`.
6. The sign-out starts in a session of its own, with no controlling terminal, its input not the terminal and its output still the person's terminal.
7. A run on a subscription account, or of the removed kinds `claude` and `chatgpt`, records its cost as an API-rate equivalent derived from the account's kind, with no new records version.
8. The first sign-in with ChatGPT registers a client through `dynamic_agent_client`, and a later one reuses the issued client; the machine keeps one host ID; and `--remove` keeps the issued client and the host ID for a later sign-in.

**Why:**

- The boundary opens what lies beneath those names to every run of the account, so a session could leave a file there for the next run; held to their kinds, no false hold falls on another run's renewal, and no folder named by a pattern's text widens a later run.
- The pinned CLI takes its renewal lock by making a folder, so a check held to plain files would hold the account whenever it fell inside another run's renewal, and for good after a renewal killed midway.
- A session cannot make a folder above the one it is opened, and without `projects/` it writes no history.
- The `--init-only` start leaves the session's ID out, so on the account's folder it could not make its own folder in `session-env/`, which is opened to the run's ID alone; and the proof needs no login.
- `<account>.lock` is the path the pinned CLI tries for a lock of its own beside its config folder, and a name the CLI never uses leaves nothing to prove.
- Started in a background group of the terminal's own session, the sign-out can be stopped by the terminal's job control, under `stty tostop` at its first line. A person's Ctrl-C must reach saasy, since the sandbox runtime exits 0 when SIGINT or SIGTERM ended what it started, so the CLI's exit cannot say it was stopped.
- OpenAI asks that the issued client and the host ID be kept for a later sign-in.

**Rejected:**

- Any folder accepted as a lock: the boundary opens what is beneath the name, so a session could leave files there for the next run.
- A probe of the lock's kind first: the rule is right whichever kind the vendor uses.
- The proof given a session ID of its own, with that ID's folder opened in the account's folder: more of the folder opened for a step that needs no login. The run's own ID handed to the proof: the launcher keeps it out on purpose, and whether the vendor then takes it again for the session is unproven.
