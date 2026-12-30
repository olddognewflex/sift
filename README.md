# Sift

**Engineering clarity, backed by evidence.**

Sift is a multi-agent software engineering audit tool that evaluates architecture, correctness, performance, security, and maintainability through evidence-driven analysis and pragmatic recommendations.

Rather than simply identifying potential problems, Sift challenges its own findings, validates supporting evidence, and prioritizes improvements based on actual engineering impact.

**Find what matters. Prove what doesn't work. Preserve what does.**

## Why Sift?

Traditional static analysis tools excel at identifying specific classes of defects. AI-assisted code reviews can reason about broader architectural and implementation concerns, but often produce speculative findings, unnecessary refactoring recommendations, and advice disconnected from a project's actual requirements.

Sift is designed to bridge that gap.

It approaches software reviews as a coordinated engineering investigation, using specialized agents to examine different aspects of a system and an independent validation stage to challenge their conclusions.

The goal is not architectural perfection.

**The goal is the simplest robust architecture that meets the system's real requirements.**

## Core Principles

### Evidence Over Opinion

Every actionable finding must be supported by traceable evidence, such as source code, execution paths, test results, or performance measurements.

Speculation is explicitly distinguished from verified defects.

### Pragmatism Over Purism

Architectural recommendations must justify their complexity.

Sift does not recommend microservices, design patterns, abstractions, or rewrites simply because they represent fashionable engineering practices.

### Independent Validation

Findings are challenged before being accepted.

The validation process evaluates evidence, investigates counterexamples, and rejects unsupported conclusions.

### Read-Only by Default

Auditing should not modify the project being evaluated.

Sift separates investigation from remediation and requires explicit authorization for potentially destructive operations.

### Context Matters

Engineering decisions are evaluated against actual project requirements, scale, operational constraints, and business objectives.

A solution appropriate for a small application may be inappropriate for a distributed enterprise platform, and vice versa.

### Preserve What Works

A good audit identifies sound engineering decisions as well as problems.

Not every review needs to produce a refactoring backlog.

## Architecture

Sift uses a staged, multi-agent workflow.

```text
                 ┌─────────────────────┐
                 │  Sift Orchestrator  │
                 └──────────┬──────────┘
                            │
                 ┌──────────▼──────────┐
                 │   Discovery Agent   │
                 └──────────┬──────────┘
                            │
                 ┌──────────▼──────────┐
                 │  Risk & Scope Plan  │
                 └──────────┬──────────┘
                            │
             ┌──────────────┼──────────────┐
             │              │              │
      ┌──────▼──────┐ ┌─────▼──────┐ ┌─────▼──────┐
      │Architecture │ │Correctness │ │Performance │
      │   Review    │ │   Review   │ │   Review   │
      └──────┬──────┘ └─────┬──────┘ └─────┬──────┘
             │              │              │
             └──────────────┼──────────────┘
                            │
                 ┌──────────▼──────────┐
                 │        Pruv         │
                 │ Evidence Validator  │
                 └──────────┬──────────┘
                            │
                 ┌──────────▼──────────┐
                 │  Report Synthesizer │
                 └──────────┬──────────┘
                            │
                 ┌──────────▼──────────┐
                 │  Findings & Roadmap │
                 └─────────────────────┘
```

Additional specialist reviewers may include security, reliability, engineering standards, and testing.

### Orchestrator

Coordinates execution, manages task dependencies, tracks audit state, enforces execution policies, and collects artifacts.

The orchestrator does not independently determine whether engineering findings are valid.

### Discovery Agent

Builds an understanding of the project before evaluation begins.

Responsibilities include identifying:

- Project purpose and primary workflows
- Technology stack and dependencies
- Architectural boundaries
- Data models and persistence
- External integrations
- Deployment and infrastructure
- Testing and development conventions
- Critical execution paths
- Unknown requirements and constraints

### Specialist Reviewers

Independent agents examine the system through focused engineering perspectives.

| Agent | Responsibility |
|---|---|
| Architecture | Design, boundaries, coupling, and architectural fitness |
| Correctness | Logic, contracts, concurrency, and edge cases |
| Performance | Algorithms, queries, latency, and resource efficiency |
| Security | Trust boundaries, authorization, and vulnerabilities |
| Reliability | Failure handling, recovery, and operational resilience |
| Standards | Idioms, conventions, and maintainability |
| Testing | Test quality, critical coverage, and verification gaps (opt-in) |
| Instructions | Agent-facing text (AGENTS.md, CLAUDE.md, skills, rules): claims that restate the code, could be enforced by a tool, or are contradicted by the code (opt-in) |

Specialists generate candidate findings, not final conclusions.

### Pruv — Evidence Validator

Pruv is Sift's adversarial validation component.

Its responsibility is to challenge findings and determine whether they are adequately supported.

It investigates:

- Source evidence
- Reachability of failure conditions
- Existing safeguards
- Contradictory evidence
- Reproduction and verification steps
- Realistic impact
- Proposed remediation trade-offs

Findings may be accepted, rejected, or returned for additional investigation.

### Report Synthesizer

Consolidates validated findings into an actionable engineering assessment.

Reports distinguish confirmed defects, supported risks, unresolved hypotheses, and architectural improvement opportunities.

## Audit Workflow

1. **Initialize** — Capture repository identity, revision, configuration, and execution policy.
2. **Discover** — Map the system and identify important execution paths.
3. **Plan** — Prioritize review areas based on complexity, risk, and business impact.
4. **Review** — Execute specialized engineering investigations.
5. **Validate** — Challenge findings and verify supporting evidence.
6. **Report** — Produce an engineering scorecard and prioritized remediation plan.
7. **Track** — Optionally convert approved recommendations into development tasks.

Each stage produces structured artifacts that can be inspected, reused, and independently validated.

## Findings

Sift findings are structured, traceable, and tied to a specific source revision.

A finding includes:

- Unique identifier and category
- Description and affected locations
- Severity and confidence
- Supporting evidence
- Triggering conditions
- Expected impact
- Recommended remediation
- Alternatives and trade-offs
- Validation status
- Verification criteria

Severity and confidence are evaluated independently.

A potentially serious issue with insufficient evidence must not be presented as a confirmed defect.

## Reporting

Sift is designed to generate three primary reports.

**Executive Summary** — Engineering health, key strengths, significant risks, and recommended priorities.

**Architecture Audit** — Detailed technical findings, supporting evidence, system context, review coverage, and engineering scorecards.

**Remediation Plan** — Prioritized changes with acceptance criteria, verification steps, and implementation considerations.

Machine-readable JSON artifacts accompany Markdown reports to support integrations and automation.

## CLI

```bash
make build                      # builds bin/sift (Go 1.27+), stamped with git describe
make install                    # installs sift into $(go env GOPATH)/bin, stamped likewise
sift init                       # writes a documented sift.yaml with defaults
sift audit .                    # runs a full audit of the Git repository
sift audit . --dirty=include    # audits uncommitted changes too (default: refuse)
sift audit . --harness kiro     # runs the agents with Kiro CLI instead of Claude Code
sift audit . --yes              # proceeds even if the cost estimate exceeds cost.budget_usd
sift verify [<path>] [--run ID] [--finding ID]...
                                # re-checks an audit's established findings at the current revision
sift status [--run ID] [--json] # shows run state, tasks, cost, warnings, verify links
sift findings [--state confirmed] [--outcome fixed] [--json]
sift report [--regenerate]      # prints report paths, or rebuilds them from artifacts
sift export [--run ID] [--state confirmed,supported_risk] [--dry-run] [--retry-pending] [--record ID=KEY]
```

`sift audit` and `sift verify` exit with 0 when the run completed, 2 when results are partial, 130 when interrupted, and 1 when the run failed or was refused. A verify run where no finding could be verified (every finding `unverified`) is failed and exits 1.
Before any agent runs, either command prints a cost estimate on stderr. If the high end exceeds `cost.budget_usd`, it asks for confirmation when stdin and stderr are both terminals; otherwise (scripts, CI, agent integrations, or stderr redirected to a file) it refuses with exit 1 and creates no run, unless you pass `--yes`. Only `y` or `yes` followed by Enter confirms.
Runs are stored in `~/.sift/runs/<run-id>/`, which is never inside the audited repository.
Each run directory holds the manifest, the read-only source snapshot, every agent prompt and its raw output, the validated artifacts, and the reports.

`sift export` turns findings into issues, by default the confirmed findings of the latest audit run (never a verify run). `--state` names the full set of validation states to export; rejected and candidate findings are never exported. `--dry-run` shows what would happen and writes nothing: it never creates or edits a ticket.
Each issue is labelled with the finding's fingerprint, `sift-<12 hex digits>`, computed from its category, title words, and file paths but not line numbers, so the same finding keeps its label across re-audits.
`<run>/export/index.json` records every export, one entry per finding and target, and exporting again never duplicates entries. Exports of one run are serialized with a file lock (flock), and writing tkt exports of runs of the same repository also with `.export-<hash>.lock` in the runs directory, so on platforms without flock, such as Windows, only `--dry-run` is supported.

Locations and source evidence in each issue link to the audited commit on the repository's `origin` remote, with GitHub-style line anchors (`stats.go#L5-L9`), for `https://`, `ssh://` and scp-style (`git@host:owner/repo.git`) remotes. Sift drops any credentials in the remote URL and never prints the URL. There are no links when the audit included uncommitted changes (`--dirty=include`), when there is no `origin`, or for hosts whose file URLs work differently (Bitbucket, Azure DevOps); a commit that was never pushed gives links that do not resolve.
Links reflect `origin` when you export, not when you audited: adding or changing it makes the next export rewrite that run's Markdown documents once, but tickets already created are never updated.

`export.target` in `sift.yaml` selects the target:

- **`markdown`** writes one document per finding to `<run>/export/<finding-id>.md`, with front matter (`type`, `priority`, `labels`) that `tkt apply --new --file <doc>` accepts. Exporting again rewrites only documents that changed. It never runs tkt.
- **`tkt`** creates one ticket per finding with the `tkt` CLI, always run in the audited repository: `tkt create` (confirmed findings are a Bug, others a Story; severity critical to info maps to priority Highest to Lowest), then `tkt edit --add-label=sift --add-label=sift-<fingerprint>`. The index records each ticket's key and is saved after every ticket action; if labelling fails, the ticket is recorded and the next export adds the labels without creating another. Tickets are never updated after they are created. If tkt is missing or not configured for the repository, the export fails and nothing is exported. So does a finding whose title or issue body cannot be passed to tkt (over 100 KiB, or containing a NUL byte): it blocks the whole export. `--state` can only leave out the finding's whole validation state, so the other findings in that state stay unexported until the finding's content is fixed.
- **empty** (the default) chooses automatically: `tkt` when tkt is on `PATH` and `tkt cfg ticketing.provider` succeeds in the audited repository and names a provider whose `tkt edit` can add labels, otherwise `markdown`, with a note on stderr. Today only tkt's `markdown` provider implements `tkt edit`; with jira, github, linear or openkanban a create would succeed and its labels never could, so Sift treats them as unusable, and `export.target: tkt` fails before creating anything. **This files real tickets wherever tkt finds a config**, and tkt also looks in parent directories and `$TKT_CONFIG`, so a repository inside a directory with a `.sdlc/config.toml` exports to that board. Set `export.target: markdown` to keep exports local.

Findings in one run that share a fingerprint share one ticket. Before creating a ticket, `sift export` also looks for one an earlier audit of the same repository created for the same fingerprint, and reuses it (the index records the run that created it as `source_run`). tkt cannot search tickets by label, so this check reads the other runs' export indexes, and has limits:

- It only sees runs in the same runs directory, for exactly the same recorded repository path. Deleting a run forgets its tickets.
- A closed ticket still counts: the finding is not filed again. So does a ticket moved or deleted in the tracker: Sift only knows the key it recorded.
- A finding whose title words, category, or file paths changed has a new fingerprint and gets a new ticket.
- Pointing tkt at another board (a different config or `TKT_CONFIG`) is not detected: tickets recorded for the old board are reused.
- Deleting or losing a run's own `export/index.json` forgets its tickets, unless another run of the same repository recorded them: exporting that run again files its findings again.

Writing tkt exports of runs of the same repository (with the same scope: same runs directory, exactly the same recorded path) run one at a time, so two at once do not both create a ticket for one finding. The second says on stderr that it is waiting, and once the first finishes reuses its tickets; Ctrl-C while it waits exits 130 with nothing exported. Exports of other repositories, Markdown exports and dry runs do not wait for that; a Markdown export or dry run still waits for a writing export of its own run, as before. So a dry run of another run alongside a writing export may report `would create` for a ticket that export is filing.

tkt create can fail after it has filed the ticket (it takes several steps with the tracker), so before each create Sift records the finding as *pending*, and replaces that with the ticket's key once tkt prints it. If the create fails, times out (after 10 minutes), prints no usable key, or Sift is stopped while it runs (a second Ctrl-C, or a kill), the finding stays pending. A pending create blocks its fingerprint: until it is resolved, exports of this run or of any other run of the repository (as for reuse, in the same runs directory) skip every finding with that fingerprint that has no known ticket, name it and the run on stderr, and exit 1; a `--dry-run` exits 1 too. To resolve it, look in tkt for a ticket with the summary the message gives:

- If the ticket exists, run `sift export --run <run-id> --record <finding-id>=<key>` (repeatable, or comma-separated; finding IDs belong to one run, so the messages always name it). Sift records the key, as if it had created the ticket, and labels it, and other findings with the same fingerprint reuse it if this run has no ticket for that fingerprint yet (otherwise they keep the existing ticket, and Sift warns). It warns, but goes ahead, if the key is already recorded for another fingerprint or the fingerprint already has another ticket.
- If not, run `sift export --run <run-id> --retry-pending`, which creates tickets for this run's pending and blocked findings. The new ticket is recorded in the run being exported; a pending entry in another run stays pending until that run is exported with `--record` or `--retry-pending`, but no longer blocks findings once a ticket for its fingerprint is known.

A first Ctrl-C lets a create in progress finish and records it, then stops; Sift says it is waiting. If saving the index fails right after a create, the error names the new ticket and the `--record` command that records it. tkt runs without a terminal (stdin is `/dev/null` and it has its own process group), so a tkt adapter that stops to ask a question waits until the 10-minute timeout, and the finding stays pending.

`sift verify` re-checks the confirmed and supported_risk findings of an audit run (the latest by default) against the repository's current revision, in a new run linked to the audit ([ADR 0006](docs/decisions/0006-verify-runs.md)). Each finding gets an outcome: `fixed`, `still_present`, `cannot_tell`, or `unverified`. The repository defaults to the path the audit recorded; pass a path if it has moved (it must contain the audited commit). `sift status` shows the link from both runs, and `sift findings --outcome` filters a verify run's findings by outcome.

## Using Sift from Claude Code or Kiro CLI

`make install install-integrations` installs `sift` and two user-level integrations that run an audit and summarize the validated findings, and can re-check an audit's findings after you commit fixes (`sift verify`):

- **Claude Code:** the `/sift-audit` skill (`~/.claude/skills/sift-audit`). In any repository, run `/sift-audit`, or e.g. `/sift-audit . --harness kiro --dirty include`. It runs the audit in the background and asks how to treat uncommitted changes. After committing fixes, ask it whether the findings are fixed and it runs `sift verify` and reports each finding's outcome. Reading the results after the background audit finishes may prompt for permission; to avoid that, allow `Bash(sift findings:*)`, `Bash(sift status:*)` and `Read(~/.sift/runs/**)` in your Claude Code permissions. (A broad `Bash(sift:*)` would also pre-approve `sift export`.)
- **Kiro CLI:** the `sift-audit` agent (`~/.kiro/agents/sift-audit.json`). Start it with `kiro-cli chat --agent sift-audit` and ask it to audit the repository, or to re-check the findings after fixes. Only `sift audit|verify|findings|status|report` and read-only `git status` are pre-approved; anything else asks first.

`sift export` is deliberately not pre-approved in either integration, because it writes files and can file tickets.

Either integration can use either harness: the chat you start it from and the harness Sift runs its own agents with are independent. Sources are in [integrations/](integrations/); re-run `make install-integrations` after updating Sift.

## Current Status

The MVP (Phase 1) is implemented:

- Discovery, Architecture, and Correctness agents
- An opt-in Instructions reviewer (`audit.reviewers: [architecture, correctness, instructions]`): it classifies each claim in the inventoried agent-facing files as `restates_code`, `enforceable`, `contradicted` or `judgment`, with evidence, and recommends deletions and enforcement without editing anything. It is skipped when the snapshot has no such files.
- An opt-in Testing reviewer (`audit.reviewers: [architecture, correctness, testing]`): it reports critical paths no test exercises, tests that cannot fail, and failure handling that is never tested. It reads the tests and never runs them. In two single-trial runs of its one benchmark fixture it found all 4 planted gaps with no false positives ([details](docs/benchmark.md#testing-reviewer-first-measurements)).
- Pruv validation
- A mechanical evidence gate
- Deterministic Markdown reports
- Claude Code and Kiro CLI harness adapters, both checked by a live conformance suite

What's built and what isn't: [docs/architecture.md](docs/architecture.md).
Key decisions: [docs/decisions/](docs/decisions/).
Artifact JSON Schemas: [schemas/](schemas/).
Versions and release tagging: [docs/releasing.md](docs/releasing.md).

Requirements: Git, and either Claude Code 2.1.311 or later or Kiro CLI 2.34.2 or later on `PATH`, signed in. Select the harness with `harness.name` (`claude-code` or `kiro`) in `sift.yaml`.

Agents run read-only against a snapshot. The harness enforces this, but it is not an operating-system sandbox. See [ADR 0002](docs/decisions/0002-claude-code-harness.md) (Claude Code) and [ADR 0005](docs/decisions/0005-kiro-harness.md) (Kiro) for exactly what is and isn't guaranteed. Kiro cannot enforce `max_budget_usd`.

Two separate spend limits apply. `agents.max_budget_usd` (default $3) caps each agent execution and is enforced by the harness (Claude Code only). `cost.budget_usd` (default $15; 0 disables it) is checked against the whole run's pre-run estimate, which Sift computes from configured rates in `cost.rates`. Those rates are uncalibrated guesses: each run's manifest records the estimate next to the actual reported spend (`sift status` shows both), so they can be tuned. See [ADR 0007](docs/decisions/0007-pre-run-cost-estimate.md).

## Technology Direction

Sift is intended to use:

- **Go** for the CLI and orchestration engine
- **JSON Schema** for artifact contracts
- **Markdown** for agent definitions and human-readable reports
- **Filesystem-based persistence** for audit runs and state
- **Pluggable harness adapters** for AI agent execution

Sift should remain independent of any specific AI provider or coding harness.

Potential integrations include Claude Code, Codex, and other compatible agent execution environments.

## Development Roadmap

Phase 1 is complete. Later phases are listed in priority order, though some groundwork has landed early; items marked *(shipped)* are built and the rest are planned.

### Phase 1 — Minimum Viable Audit

- CLI foundation
- Repository discovery
- Architecture reviewer
- Correctness reviewer
- Evidence validator (Pruv)
- Structured findings
- Markdown reports

### Phase 2 — Close the Loop and Measure Quality

Close the audit → issue → fix loop, and put numbers on finding quality.

- Export confirmed findings as issues (`sift export`, Markdown and tkt targets) *(shipped)*
- Re-check findings after fixes in a linked run (`sift verify`) *(shipped)*
- Pre-run cost estimate and budgets *(shipped)*
- Benchmark v0: precision and recall over fixture repositories ([docs/benchmark.md](docs/benchmark.md)) *(shipped)*
- Fixes from Sift's audits of its own code, and harness hardening

### Phase 3 — Widen Reviewer Coverage

Each new reviewer must be measured against the benchmark and add signal, not noise. Testing comes first because its findings are easiest to evidence, then Security, then Reliability and Performance. The Instructions reviewer landed early, opt-in. The Testing reviewer is opt-in too: it is measured on one fixture so far, and it adds cost to every run.

- Testing reviewer (opt-in): untested critical paths, tests that cannot fail, and untested failure paths *(shipped)*
- Security reviewer
- Reliability and Performance reviewers
- Instructions reviewer (opt-in): checks agent-facing text (AGENTS.md, CLAUDE.md, skills, rules) for claims that restate the code, could be enforced by lints or tests, or are contradicted by the code, and reports them in the audit *(shipped)*
- Instruction-file inventory and claim classification, which the Instructions reviewer builds on *(shipped)*

### Phase 4 — Standards Reviewer

- Standards reviewer: idioms, conventions, and maintainability. It comes last because it is the reviewer most at risk of producing opinion rather than evidence.

### Phase 5 — Instruction Ablation Eval

Opt-in and experimental. It measures, rather than argues, whether a project's agent-facing text helps agents do real work. It is review-only: runs happen in disposable copies, the outcome is a scorecard and recommendations, and the audited repository is never modified.

- Design decided in [ADR 0009](docs/decisions/0009-ablation-eval.md); nothing is built yet
- `sift ablate`: run representative tasks under instruction conditions that differ only in the text under test, grade the results blind, and apply a prune rule fixed before any agent runs
