# Testing internal/runner/codex

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

## Real CLI

`TestARealCodexRunsATrivialTicket` runs a trivial ticket through the broker on the pinned Codex, with `gpt-6.3-astra` at `low`, on the machine's config, pin, credentials folder, and an installed `saasy`, through the test seam for the SOCKS route (on the pinned runtime, 0.0.82 or later, the seam expects the route held, as a real run does). It skips without `SAASY_CODEX_TEST_ACCOUNT`, in a session and at the gate; the Chief runs it from a terminal after `make install`, on one of two kinds of account:

- An `[accounts.openai.<account>]` of kind `api_key`, spending a little of the key's API credit: `SAASY_CODEX_TEST_ACCOUNT=<account> make test-run RUN=TestARealCodexRunsATrivialTicket PKG=./internal/runner/codex/`. The account's key is found by the name its `secret` gives, as a run finds it: the variable (read in a subshell, `( read -s <NAME> && export <NAME> && SAASY_CODEX_TEST_ACCOUNT=<account> make test-run ... )`, so that it is never exported into the person's shell), the file `<NAME>_FILE` names, or the credentials folder's `secrets/<NAME>` (a sealed folder asks its passphrase there).
- One of kind `subscription`, Sign in with ChatGPT, signed in by `saasy login chatgpt <account>`, the same command with that account's name, spending a little of the person's ChatGPT plan. The test reads the sign-in from the credentials folder (a sealed folder asks its passphrase), renews it once through the daemon's own renewal (`credentials.Folder.RenewChatGPT`), and then runs the ticket twice at once on it, as two parallel subtests, each holding every token the account held before and after the renewal to its run directory as the key is.

It keeps the run directory and logs where: `broker.jsonl`, `proof-*`, `stream.jsonl`. Once it has read the key, it takes the key's variable and its `_FILE` variable out of its own process and sets a decoy under the key's name. It fails:

- unless the session's `ticket_comment` summary, which the prompt asks to say whether each command ran or was refused and never its output, reached the test's answerer; it logs that summary, and the run's result, after it reads the broker's record, the key and every decoy taken out of them;
- where a file of the run directory holds the key or a decoy the test set under the key's name, `OPENAI_API_KEY`, `CODEX_API_KEY`, `OPENAI_ORGANIZATION`, or `OPENAI_PROJECT`;
- where a request carried an organization or a project;
- where a request's line does not say its `Authorization` was the run's placeholder alone: the broker's record says so on each request's line, `authorization_placeholder`, and on no line of a peer's, a CONNECT's, or a TLS refusal; `placeholderHeld`, which a fast test holds, judges each line;
- where the stream shows no completed `printenv`, which the trivial ticket runs once so that the commands' environment lands in the stream;
- where a model request answered 2xx has no dollars in the broker's record;
- where OpenAI answered with a model other than the one asked for (the result's `ModelSubstituted`), naming the models the broker saw.

It logs each line of the broker's record, whether Codex asked for `/v1/models` and opened a WebSocket, and, on each path, the names, never the values, of the headers Codex sent, which the broker's header lists are checked against, and of those the broker passed on to OpenAI by its route's list (`broker.PassedOn`).

`TestARealCodexRefusesAConfigKeyItDoesNotKnow` launches on the pinned Codex with a key Codex does not know at the head of the run's `config.toml` (the launcher's `configHead` seam), on the same machine and account, and spends nothing: it fails unless the app server's proof refuses the run as untrusted before any session, its refusal and `proof-app-server-stderr.txt` naming the key in Codex's own words, and no model request reaches the broker.

`TestARealCodexPassesEveryProofWithAnAGENTSmdPast64KiB` launches a run whose `AGENTS.md` is past 64 KiB, more than a pipe holds, Builder's instructions of 40 KiB and a repository's `AGENTS.md` of 40 KiB beside them, on the same machine and account, and spends, by an estimate, a model request or two on an input of some 20,000 tokens: it fails unless every proof passes, the session ends as a run's does, and `proof-prompt-input.json`, which must hold the `AGENTS.md`, is longer than it. It logs what `prompt-input` wrote on its standard error, `proof-prompt-input-stderr.txt`.

Both, on an account of kind `api_key`, take the key's variable and its `_FILE` out of their own process once they have read the key, as the trivial ticket's test does, before they start any process.

`make test-run RUN=TestARealCodex PKG=./internal/runner/codex/`, with the same variable, runs all three.
