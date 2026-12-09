---
status: intact
layer: framework
keeps-guarantee: yes
---

# How a Codex run's broker holds its certificate, counts and prices its turns, records its refusals, and answers Codex

*Status: intact.*

**Decision:**

1. The broker's CA is the run's own, made at launch and held in memory: ECDSA P-256, valid for the run's bound and an hour, its name constraints marked critical and permitting the model host's names alone (`broker.Host`, `api.openai.com`), every IP range excluded, path length 0. Only its certificate is written, to the run directory; no CA key is ever on disk.
2. A model request answered with a success status counts as a turn however its stream ends. Its tokens are read from whichever last event carries usage (`response.completed`, `response.incomplete`, or `response.failed`), and a stream cut short with no usage is priced from its request body's size as uncached input and recorded as an estimate.
3. Dollars are each response's tokens priced at API rates from a table saasy keeps per model and dated (`broker.prices`), the tier above 272K input tokens kept (`longContext`) and reasoning tokens priced as output; the user may override the table.
4. A Codex run's refused commands come from the guard's own record: each refusal is written by the guard to a file in the run's folder (`policy.GuardRecordFile`), which the launcher reads after the session.
5. The run record says `harness` where it said `vendor`, and `session_end` says `server` where it said `vendor`; an older record is read as the new, never rewritten.
6. The broker answers each request it refuses with the status Codex's own retries take as meant: a WebSocket upgrade with the one on which Codex falls back to HTTPS at once and for the session; a body it refuses with one Codex does not retry; a request past a cap with the answer Codex parses as a spent limit and never retries.
7. The runner's real-CLI tests run through a test-only seam that expects the SOCKS route open on a runtime without its fix (`confine-check --socks-open`), and the seam's expectation flips with the pin, by the pinned runtime's version (`pin.RuntimeRoutesSOCKS`).

**Why:**

- A CA held in memory and dropped with its run leaves nothing to steal at rest and nothing to rotate; Modal and Cloudflare do the same per sandbox.
- A session that reaches the runtime's proxy, as one whose preset names hosts can, would otherwise spend with neither cap counting, by closing each answer before it completes.
- Codex's `--json` stream carries no hook event, so the record is the guard's one evidence; the session can write where the guard writes, so it shows the guard at work and is no proof against a session that removes its own refusals.
- A refusal Codex retries is retried several times first: answered as Codex takes it, the WebSocket's seven seconds a run go, and a refused body or a spent cap is not tried again.
- Until the runtime is fixed a command can reach the model host around the broker, and "the broker sees every request" would be false.

**Rejected:**

- One long-lived CA in the credentials folder: a key at rest for no gain.
- The turn counted with no dollars, which leaves the dollar cap blind to it.
- The stream's text as the record of refusals, which the model's words can fill.
