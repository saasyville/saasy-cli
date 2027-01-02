# Saasyville

> [!WARNING]
> **Saasyville is early work, not yet ready for use.** There is no release to install, and its commands, files, and interfaces change without notice.

Welcome to Saasyville, a town of workshops where you are the Chief Architect, an Architect agent draws up the blueprints with you, and Builder agents build from them.

In plain terms, Saasyville is a software factory where you hold the intent and sign-off authority. You say what is to be built; agents plan it, build it, and test it; and you decide what merges. It stands on three pillars:

- **Governance.** Each agent has bounded autonomy: it acts on its own only inside a role whose limits are enforced in code, never left to its instructions. Every ticket and every run is recorded, and what merges is yours to say.
- **Across providers.** It is built to work across model makers and code hosts, so the governance is Saasyville's own, the same whichever model maker you use.
- **Self-hosted.** It runs on your own machine, on your own accounts with the model makers and your code host. No Saasyville service stands between you and your agents.

## How it works

You work with one agent, the **Architect**. Together you decide what to build and how. Each body of work is a **track**, and its design is written down as **decisions** and **specs**, all kept in the project's **studio**. Once you agree the next piece of a track, the Architect breaks it into **tickets** and files them.

Other agents, the **Builders**, take the tickets. Each Builder works in one repository. Its change must pass the **gate** before its pull request is opened. The pull request is then reviewed: by **readers**, review agents the Architect sends; by any people the project's **charter** names as reviewers; and by you. You merge it, or you approve it and Saasyville merges it, once you have [set that up](#merging-by-your-approval).

Every ticket and every run is kept in the project's **records**. Each word in bold is in the [Glossary](#glossary).

Everything runs on your machine: the daemon, each agent's session, and the sandbox around it. What a session reads is sent to its model maker, under your account and that maker's terms, and what a run pushes goes to your code host. Saasyville itself has no server and no account, and sends no telemetry.

Saasyville's command is `saasy`. Its files on your machine are in `~/.saasy/`, and each repository it works in keeps Saasyville's files in a `.saasy/` folder of its own, committed with its code: its gate's checks, its risk areas, and the Builder's notes on it.

## What it needs

Saasyville runs today on macOS and requires:

- git 2.45.1 or newer;
- Go 1.27 or newer, to build Saasyville from its source until there is a release;
- Node;
- Anthropic's sandbox runtime;
- Claude Code, which the Architect runs in, and Codex for any Builder on it, each at the version Saasyville is tested on;
- a Claude plan or an Anthropic API key, and a ChatGPT plan or an OpenAI API key for Builders on Codex;
- a GitHub account for your repositories.

Each person signs in with their own login and never shares one. An API key is the route both model makers prefer for tools like this one, and a Claude plan is used through Claude Code's own sign-in, whose login Saasyville never reads. The keys and sign-ins Saasyville does hold, such as an API key, a ChatGPT plan's sign-in, in app mode, your GitHub App's key, and the key of the [reviewer App](#what-each-code-host-and-plan-can-enforce), are kept in a credentials folder on your machine that no agent's session can reach, which you can seal under a passphrase.

## Glossary

The words Saasyville uses in its own sense. A word with a section of its own has one line here and a link to that section.

### People and roles

The roles' limits and kinds are in [Agent roles](#agent-roles).

| Word | What it means |
|---|---|
| **Role** | What an agent's runs may see and reach and what their output may do, enforced in code, with an identity of its own. |
| **Kind** | A kind of work within a role. It changes the agent's instructions, never its limits. |
| **Harness** | A model maker's own coding agent program, such as Claude Code or Codex, which an agent's session runs in. Saasyville starts it with the session's model, effort, limits, and instructions. |
| **Chief** | Short for Chief Architect, the seat you hold: the person in charge of a project, who decides what is built and what merges. |
| **Architect** | The agent role you plan with. |
| **Builder** | The agent role that builds tickets in one repository. |
| **Inspector (planned)** | The agent role that reviews and audits the Builders' work. |
| **Researcher (planned)** | The agent role that does research on the web, and once it is built, the one role that reaches it. Each run answers the questions in its brief with one report. |
| **Wrecker (planned)** | The agent role that tests the product by running it, such as turning a reported bug into a failing test, or trying to break the product with hostile inputs, security probes, and load. |
| **Surveyor (planned)** | The agent role that measures a product's data. |
| **Reader** | A review agent the Architect sends to read a pull request from a fresh session, at the depth its risk level sets. It reports its findings and never approves; the Architect sends back what holds. Until the Inspector is built, readers stand in for it: a reader works inside the Architect's limits, with no limits or identity of its own, and is told, not held, to change nothing. |

### Work

| Word | What it means |
|---|---|
| **Project** | The code repositories built together, with the parts Saasyville keeps for them. See [Projects](#projects). |
| **Studio** | The project's knowledge, kept in git. See [The studio](#the-studio). |
| **Charter** | The project's grant of authority. See [The charter](#the-charter). |
| **Records** | The project's truth: every ticket and every run. See [The records](#the-records). |
| **Media (planned)** | The images, recordings, and documents a project keeps, beside its other parts and outside git. |
| **Track** | A named body of work with a start and an end, planned in the studio. |
| **Spec** | What one area of the system does, enough to build from. A living spec is rewritten as the code changes, so it always says what exists now. |
| **Decision** | A design choice written down with why it was made and what was rejected. It is never rewritten: a later decision replaces it. |
| **Ticket** | One piece of work in the records: a task, with what must be true when it is done; a note; or a dispute between Builders, for the Architect to rule on. |
| **Risk level** | How far a mistake in a change could reach, from 1 to 5. A ticket's level is set when it is filed, and a pull request's is its riskiest file's. The level sets how deeply the change is reviewed, and which Builders may take the ticket. |
| **Tier** | How far an agent setup is trusted, from 1 to 5, a setup being one role, kind, harness, model, and effort. A Builder takes tickets up to its tier's risk level: above it, only on your word, or where no Builder on the repository that takes tasks reaches that level, its pull request then reviewed at the ticket's level. You move a tier, from the counts Saasyville keeps of each setup's work; Saasyville moving tiers on its own measures is planned. |
| **Run** | One go at a ticket: a Builder's session, the gate, and a pull request. |

### Machinery

| Word | What it means |
|---|---|
| **Gate** | The checks a change must pass before its pull request opens: the repository's own tests, linting, and type checks, and Saasyville's own, such as that the change is no larger than its limit. A check that cannot run counts as failed. |
| **Boundary** | The sandbox around each agent's session: what it may read and write, and which hosts it may reach. See [The sandbox and the virtual machines](#the-sandbox-and-the-virtual-machines). |
| **Daemon** | The background process that picks up ready tickets, starts their runs, and watches their pull requests. |

## Agent roles

Saasyville does not make agents. It runs the model makers' own, each in a role, and the role is what Saasyville adds: what the agent can see and reach, what its output may do, and an identity of its own in the records and in git, all enforced in code. A new role is earned only by work that needs limits no other role has. Work that differs only in what it asks of the model is a kind of an existing role: a kind changes the agent's instructions and how its work is counted, never its limits.

One rule holds for every role: none holds all three of private data, content it cannot trust, and a way to act outside its boundary. An agent with all three can be steered by what it reads into leaking data or acting against you, however capable it is. A job that needs all three is split into two runs, each reading the other's report as data. Today the Architect is the exception: it still reaches the web until the Researcher is built, so its session is yours to watch. Where a charter lets Saasyville post the Architect's requests for changes with no one looking first, those posts give the Architect a second way to act outside its boundary, as [Known limits](#known-limits) says.

As models grow more capable, one model may come to do every kind of work well. The roles stay, since they guard against what an agent reads, not against what it cannot do.

You hold the one seat with no limit: as the Chief, you decide what merges (and, once that is built, what may merge on its own), you change the charter, and you approve every act on a live outside service: setting `unseen_requests` is your approval, given in advance, of the posts of the [reviewer App](#what-each-code-host-and-plan-can-enforce).

| Role | What its runs can see and reach | What its output may do | Kinds |
|---|---|---|---|
| **Architect** | The studio, and the folders you open to it, read-only unless you grant writes; the web, until the Researcher is built | Writes the studio, files tickets, and sends pull requests back with requests for changes; never code | design |
| **Builder** | Its own clone of its repository and the folders you open to it; no code-host credential | Commits on its own branch, which Saasyville pushes and, once the gate passes, opens as a pull request it cannot merge | code, integration, contracts |
| **Inspector (planned)** | Read-only: the folders named for its run; no web | Reviews that can send work back, never approve, in place of the readers; audit findings; research reports for the Architect | review, audit, source research |
| **Researcher (planned)** | The web; none of the project's files | One report answering its brief | — |
| **Wrecker (planned)** | An isolated container or virtual machine with no internet, and test data alone | A failing test that reproduces a bug, and findings from testing the product, kept private where they concern security | — |
| **Surveyor (planned)** | One read-only database credential, that database alone; no web | Aggregates and the queries behind them, never a person's rows | — |

## Projects

Everything in Saasyville happens inside a project: the code repositories built together, and the parts Saasyville keeps for them. You are the Chief of each project you run, and each has its own Architect and Builders. One machine can run several projects.

A project has four parts: the studio, the charter, the records, and media. Media is planned: it will hold a project's images, recordings, and documents, outside git. Today the studio, the charter, and the records are each a git repository of their own, kept on your machine, or on your code host where you give it a remote, which you keep private.

### The studio

The studio is the project's knowledge, kept in git: the one place where you and the agents find what the project is and how it works. The Architect writes it, and you read each change before you sync it, which commits and pushes it. It holds:

- **the blueprints:** the project's domain and its words, the living specs of what the system does, the decisions with why each was made, and verified facts about outside tools;
- **criteria and rules:** `criteria/` holds the values used to judge work and `rules/` holds the project's own rules, both at the studio's top;
- **the project's handoff:** `studio/handoff.md`, the first file a new Architect session reads, points to the active tracks' handoffs and holds work that belongs to no track;
- **the tracks:** the plan, each track's file, and a `handoff.md` in each track's folder for its own work;
- **research:** the reports a decision rests on;
- **skills, workflows, and subagents:** the project's own procedures and helpers for its agents.

A Builder's run gets the blueprints, the Builders' skills, the shared skills, and the project's rules for Builders. The handoffs, tracks, and research stay with you and the Architect.

### The charter

The charter is the project's grant of authority, and only you change it: the Architect may draft a change, and you apply it. It names the project's Builders and the repository each works in, the model and effort each runs at, the caps on each run (turns, cost, time, and the size of its change), who besides you may review, and the Architect's settings. Saasyville checks it every time it opens it. No charter loosens a role's boundary or the rules beneath the Architect's settings; the few limits that can be weakened at all are weakened only by an opt-in the charter names, such as unattended runs in the weaker mode, Apple's build tools, or the Architect's requests for changes posted with no one looking first, each recorded every time it is used.

### The records

The records are the project's truth: every ticket, every change to its state, and every run, with what each run cost. They are kept in git, and only Saasyville writes them: no agent writes them directly, and each entry names the role that made it. A ticket is worked by one run at a time, never two.

## Why it works this way

- **Agents are capable, and untrusted.** A smarter agent can still be turned by what it reads, so each works inside its role's limits ([Agent roles](#agent-roles)), and nothing an agent writes reaches your code without passing the gate and review. The limits are held in code, where a refusal holds every time; an instruction to an agent is only a request. Where the code host can hold the rule, the host itself stops an agent's pull request from being merged with no person's approval: [What each code host and plan can enforce](#what-each-code-host-and-plan-can-enforce) says where it can.
- **Your say is yours.** You hold the intent and the sign-off because the project is yours, not because an agent could not do more.
- **The process is the product.** A ticket written from a spec, a gate every change passes, the reviews, and a record of every run are what make an agent's work safe to merge, whichever model wrote it.

## What it works with

Saasyville runs each agent in its model maker's own harness, on your accounts with them, and works through your code host. Each row is a part built to take more than one provider: what fills it today, and what is planned.

| Part | Today | Planned |
|---|---|---|
| Builders' harnesses | Claude Code (Anthropic) and Codex (OpenAI) | Other model servers and harnesses, each allowed only by a project's charter; then Antigravity (Google) |
| Model accounts | A Claude plan or an Anthropic API key; a ChatGPT plan or an OpenAI API key | A Google AI plan or a Gemini API key; Amazon Bedrock, Google Cloud, and Microsoft Foundry |
| The Architect's harness | Claude Code | Codex and Antigravity |
| Code host | GitHub | GitLab |
| Machine | macOS | Linux, natively or in a virtual machine on your Mac; later, a macOS virtual machine for work only a Mac can do, and Windows |
| Sandbox | Anthropic's sandbox runtime | None yet |
| Where a project's parts are kept | Git repositories, one each for the studio, the charter, and the records | Kept by Saasyville itself, on your machine |
| Tracks | Saasyville's own, kept in the studio | Linear projects and Jira epics, each read as a track |
| Where work comes in | You and the Architect | GitHub Issues, Linear, Jira, and error alerts, each item a note the Architect turns into a ticket for you to schedule |

Whichever tracker holds the tracks, the tickets stay in the records. The models and efforts each agent may run at are Saasyville's list, which `saasy roster` prints; a project's charter picks from it.

Saasyville rests none of a Builder's limits on its model maker: the sandbox, the gate, and the role's limits hold the same whichever harness runs, and the maker's own settings are only a backstop. The Architect's session is the exception today: its limits are its harness's own sandbox and rules, which Saasyville writes from the charter.

### The sandbox and the virtual machines

Each Builder's session runs inside Anthropic's sandbox runtime, which uses the operating system's own sandbox: Seatbelt on macOS, and bubblewrap on Linux. Saasyville writes its settings for each run. The session reads nothing in your home folder but its own clone and the few folders its run needs, writes only to its clone, its run's own folders, and, on a Claude plan, its account's login files, and reaches only the hosts its run names, such as its model maker, which the sandbox checks by name without reading what is sent. The session asks no one for approval, since no one answers its prompts: the sandbox and Saasyville's rules on its commands hold it, never a prompt. Before the session starts, Saasyville tests those walls from inside, and refuses the run if one does not hold. The gate's checks run in the same sandbox with no network at all. The Architect's session runs in its harness's own sandbox, under settings Saasyville writes from the charter.

Runs go on macOS alone today. Linux is refused until the sandbox is proven to hold there.

The sandbox shares your machine's kernel and your user account, and it closes what it denies by listing it. A virtual machine is the planned second wall, since it sees nothing of your machine but the folders shared with it. One Linux virtual machine, started at login and off unless you turn it on, will hold the runs and none of your secrets. Inside it, the sandbox stays around each run and walls the runs off from each other, while the daemon and the keys it holds stay outside, on your machine. The tests that cannot run inside a sandbox are kept out of the gate, and you run them yourself today; they are planned to run there too. Work only a Mac can do, such as building an iOS app, stays on your Mac inside the sandbox, and a macOS virtual machine for it is planned later.

### What each code host and plan can enforce

Code hosts are different from model makers, since one of Saasyville's limits rests on the host. A run pushes its branch and opens its pull request under an identity on the code host. That identity must not be able to merge its own pull request without a person's approval, and Saasyville does not rest that on the run's good behaviour: the host's own rule stops it. On GitHub, whether that rule can be set depends on the repository and its plan:

| Repository on GitHub | What stops a run from merging its own pull request without an approval |
|---|---|
| Public, on any plan | A ruleset on `main` requiring an approval, which the run's App cannot give its own pull request |
| Private, on a paid plan (Pro, Team, or Enterprise) | The same ruleset |
| Private, on the free plan | Nothing: the free plan gives a private repository no protected branches and no required reviewers, so Saasyville runs there in the weaker mode |

GitHub, on github.com, is the one host served today, and GitLab is planned.

A run takes its identity in one of two modes, set for each host in the machine's config. Token mode is the default, so app mode is one you choose. In app mode, it works under a GitHub App you register yourself, on the account or organisation that owns the repositories, and its tokens last an hour. In token mode, it works on your own token. `saasy run --help` says what each mode needs.

The reviewer App is a GitHub App of its own that you register yourself, apart from any App a run uses, with Pull requests write and Metadata read and nothing else, installed on the repositories Saasyville works in. Its client ID goes in your code host's entry in the machine's config, as `reviewer_app_client_id`, and its key in the credentials folder, where only the daemon holds it: no run and no agent's session is handed it. Where that folder is sealed, start `saasy serve` at a terminal, which asks for its passphrase; started without one, the daemon reads no key of the App and leaves it unused. `saasy serve` refuses to start if GitHub says the App holds Contents write, since its approval could then count toward a merge, and posts nothing under it while it does; under it, Saasyville sends requests for changes alone, never an approval, and it cannot push or merge. Name its bot in your project's charter, in the `[reviewer]` table, by the login and user ID that `saasy serve` prints at its start, and never among a Builder's `reviewers`, which are people.

With `unseen_requests = true` in that table, the daemon posts the Architect's requests for changes under the App with no one looking first, on a private repository and in a ticket's first two rounds, while the ticket waits for review, neither the project nor its Builder is paused, and the pull request's head is the commit the request was written on; until then the request waits, and its ticket says why. Without `unseen_requests`, on a public repository, and from a ticket's third round, the App posts nothing, and you post each request yourself: `saasy ticket get` shows its text, which anyone can read once it is posted on a public repository, so read it first. In token mode, post it from another login with write access, or use app mode: a review under your token's own login is read as the run's own and never acted on.

Before it claims a ticket, a run in app mode reads the rules GitHub applies to `main`. It counts the rule as held only where an active ruleset requires at least one approving review. It does not read the ruleset's bypass list, and an App on that list can merge with no approval, so keep the App off it. A rule set only in GitHub's older branch protection is not seen, so the run is in the weaker mode.

### Merging by your approval

What merges is yours to decide. You may merge a pull request by hand at any time. Or your approval on the code host is enough, and Saasyville merges by it, once three things are set up:

1. **The charter names you.** Its `[merge_queue]` table takes `approver`, your login on the code host. One person's approval counts in a project.
2. **Saasyville works as its own App there.** The host's entry in the machine's config has `identity = "app"`. In token mode, Saasyville merges nothing.
3. **The host holds a rule on `main` that asks for an approval**, as in the table above. Let it allow a squash and drop an approval once the branch changes, and keep the App off its bypass list.

`saasy charter status` says for each repository whether the first two are there, and the rule is asked for at each merge.

The Architect then says when a pull request is ready. Saasyville asks you for your review, and once you have approved it, squashes it onto `main` within minutes, while `saasy serve` runs. Only an approval that you gave after you were asked, of the very commit that the gate passed, merges anything. The ticket says why a pull request waits, in `saasy ticket get`.

Saasyville merges a pull request only while `main` stands where the gate judged the work. It cannot bring several pull requests up to date in order yet, so you merge any other by hand. Before merging, it records the approved head and base, then checks the records, this machine and `main` again.

If the merged commit fails its check, Saasyville pauses the project and explains why on the ticket. If the daemon cannot write the pause or confirm whether a merge record is missing, it holds approvals, merges and new work on this machine. Run `saasy serve status` to see why.

### The weaker mode

Where the host cannot hold the rule, Saasyville still runs, and says so. A run in token mode is always in the weaker mode, since whatever you may do, your token may do. A run in app mode is in it where the rule on `main` is not held or cannot be confirmed. Token mode needs no App, and suits a run a person starts and watches.

A run in the weaker mode warns each time, naming the host, the mode, and what it read of the rule, and its pull request says so too. The daemon, `saasy serve`, picks up tickets and starts their runs by itself; a run it starts is unattended, and one a person starts by hand is not. A repository runs unattended in the weaker mode only where its project's charter, the per-project file that lists the Builders and what each may do, allows it, with `unattended_in_weaker_mode = true` in its Builder's entry: otherwise a run the daemon starts there is refused before it claims its ticket, while a run started by hand goes on with the warning.

## Known limits

These are the places, known today, where one of Saasyville's limits is not yet held as fully as the rest. A code host's limits are a separate matter, since only the host can lift them: they are in [What each code host and plan can enforce](#what-each-code-host-and-plan-can-enforce).

- **A Claude Code run's login.** On Codex, Saasyville holds a run's key or sign-in away from the session. On Claude Code, the run's own login or key can be read by the session's commands. The sandbox's network fence and scans of what the run pushes keep it in.
- **Your own Claude Code setup.** The Architect's session loads your own Claude Code configuration, so your MCP servers and plugins load in it and run outside its sandbox, where one can give the session a way to act beyond its limits. The session does not warn you of them.
- **The Architect's command rules.** They refuse a command by how it is written, so another spelling of it can pass. The sandbox still holds such a command; past it, the session's mode decides, and in auto mode, the default, Claude Code's own check may let it run.
- **The Architect's requests posted unseen.** A charter can let Saasyville post the Architect's requests for changes on a private repository with no one looking first, with `unseen_requests` in its `[reviewer]` table. The Architect reads content it cannot trust and holds the project's private details, so such a request can carry what that content steered it to write, private details among it. The reviewer App cannot push or merge, Saasyville never approves as it, only a ticket's first two rounds are posted this way, each request is posted inside a code block and scanned first for the secrets Saasyville holds, and each post is recorded on its ticket. Making the repository public shows these requests to anyone, so read the reviewer App's reviews on its pull requests before you do.
- **Secrets in your home folder.** The Architect's sandbox closes the usual credential and history files in your home folder by name. A secret kept in another file there can be read by the session's commands.
- **Harness versions.** Saasyville pins each harness to its file's hash. It does not yet check the maker's signed checksums or the file's signature, so you compare them by hand.
- **The gate runs the branch's own tests.** A repository's tests and build run the change's own code, so a change can alter what they do, and nothing in the gate checks that a new test fails without the change. A project can turn on a check of that, which the daemon runs at night, after the merge. Your review is the backstop.
- **Apple's build tools.** A charter can turn them on for a Builder that builds iOS or macOS apps. With them on, the session can write in a few folders your own Apple builds use, if it learns their names.
- **A toolchain preset's read paths.** A preset, the settings for a repository's toolchain, can open a folder under macOS's per-user temporary folders to a Builder's reads, and the launch does not refuse it.
- **Codex's cost.** A Codex run's cost assumes that OpenAI's input count includes cache writes, which is not confirmed. If it does not, the run's cost and its dollar cap count low.
- **The credentials folder's place.** Saasyville keeps the credentials folder out of known synced folders, and out of backups by checking Time Machine. A folder inside another sync service's folder, or backed up by another tool, is not caught.
- **The credentials folder's key.** Where the folder is sealed and the daemon opened it, every run is handed the folder's key, though only a Codex run on a ChatGPT plan needs it. No agent's session is handed it.
- **A publication's secret scan.** Publishing the code scans it for the secrets Saasyville holds and the project's private words and IDs; a key of any other kind is left to GitHub's own push protection.

A security problem not listed here is reported privately, never in a public issue: open the repository's Security tab and choose "Report a vulnerability".

## Where it is going

The aim is a factory a person who is not an engineer can run: you direct it in the words of what you are building, never needing its inner workings, with the model makers and code hosts you choose. Its agents get more room as they earn it: Saasyville measures their work, and as their record grows, rules you set let them do more without your review. Their limits never loosen as their room grows, since strong limits are what make more autonomy safe, and your say over what ships stays yours.

### Roadmap

The main pieces, built and planned. The planned ones are in the order they are planned, which may change.

- [x] Builders that work tickets inside a sandbox and open pull requests for you to merge
- [x] A gate every change passes before its pull request opens
- [x] A daemon that picks up ready tickets and starts their runs, on more than one repository at once
- [x] Builders on Claude Code and Codex
- [x] Risk levels and tiers that decide which Builder may take a ticket
- [x] A pull request merged once you have approved it
- [ ] Saasyville keeping all four of a project's parts itself, on your machine
- [ ] The Architect on Codex
- [ ] GitLab as a code host
- [ ] Runs inside a Linux virtual machine that holds none of your secrets
- [ ] An existing project brought into Saasyville, its repositories and its own plans and notes included
- [ ] Builders for iOS and macOS apps, building and testing on your Mac
- [ ] The Inspector, reviewing each pull request before you read it
- [ ] Several Builders working one repository at once
- [ ] Tiers that move on Saasyville's own measures, and low-risk changes merged under rules you set
- [ ] The Architect syncing the studio itself, with a summary of each change for you
- [ ] Other model servers, each allowed only by a project's charter
- [ ] A status view in the terminal of every run, ticket, and review waiting on you, with what each cost
- [ ] A desktop notice when something needs you
- [ ] Model accounts on Amazon Bedrock, Google Cloud, and Microsoft Foundry
- [ ] An install a person who is not technical can do, kept running and up to date with no commands
- [ ] The Wrecker, the Surveyor, and the Researcher
- [ ] Work only a Mac can do inside a macOS virtual machine that holds none of your secrets
- [ ] Work brought in from GitHub Issues, Linear, Jira, and error alerts, each item becoming a ticket only on your word
- [ ] Builders and the Architect on Google's Antigravity
- [ ] Windows

## Contributing

Issues and feature requests are welcome: open an issue to report a bug, ask a question, or propose a feature. Pull requests are turned off, and outside code is not taken. Saasyville is built in a private repository from its own tickets, and this repository is a copy of its code, kept current one way. A security problem is reported privately, never in a public issue, as [Known limits](#known-limits) says.

## License

The code is licensed under the Apache License, Version 2.0; the terms are in [`LICENSE`](LICENSE).

Saasyville is an independent project, not affiliated with or endorsed by Anthropic, OpenAI, Google, GitHub, or any other company named here. Their names are their trademarks, used here only to say what Saasyville works with.
