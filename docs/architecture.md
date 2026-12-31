# Sift Architecture (MVP)

This document describes what is implemented. The README describes product
intent. Significant decisions are recorded in [decisions/](decisions/).

## Execution flow

```text
sift audit <path>
  │
  ├─ probe harness ──────────────── fail before creating a run if unusable
  ├─ inspect repository (git) ───── commit, branch, porcelain status
  ├─ apply dirty policy ─────────── refuse | head | include      (ADR 0001)
  ├─ estimate cost ──────────────── internal/cost; over budget: confirm or refuse (ADR 0007)
  ├─ create run dir (outside repo), archive agent definitions
  ├─ export read-only snapshot ──── <run>/source, digest, diff
  │
  ├─ inventory ─────────── code ─── artifacts/instruction-inventory.json
  ├─ discovery ─────────── agent ── artifacts/discovery.json
  ├─ plan ──────────────── code ─── artifacts/review-plan.json
  ├─ review-architecture ─ agent ┐
  ├─ review-correctness ── agent ┤
  ├─ review-instructions ─ agent ┤  (opt-in)
  ├─ review-testing ────── agent ┴─ artifacts/review-<agent>.json  (opt-in)
  ├─ validation
  │    ├─ assign IDs + mechanical evidence checks ── artifacts/candidates.json
  │    ├─ Pruv, one execution per finding ────────── artifacts/decisions.json
  │    └─ evidence gate (code) ───────────────────── artifacts/findings.json
  │
  ├─ integrity check ───────────── repository fingerprint before == after
  └─ report ────────────── code ─── report/*.md, report/report.json
```

The task graph is fixed in code (`internal/audit`). `Needs` dependencies
must succeed, and a task whose `Needs` didn't succeed is skipped. `After`
dependencies only order execution. Validation runs after the reviewers
whatever their outcome, so one failed reviewer still leaves the other's
findings validated. The inventory needs nothing; discovery runs after
it, whatever its outcome, so no agent works in the snapshot while it is
read. `review-instructions`, when `instructions` is listed in
`audit.reviewers` (it is opt-in), also needs the inventory: its prompt
carries the inventory's files and skipped paths. With no `text` file
inventoried it skips itself (`audit.Skipped`), and the report says why
under review coverage and limitations. A task that skips itself is not
a gap: it does not make the run partial. Inside validation, each finding's Pruv execution runs through the
same scheduler, under the same `max_parallel_agents` limit;
each decision is saved as soon as it is made. The report always runs.

```text
sift verify [<path>] [--run ID] [--finding ID]...           (ADR 0006)
  │
  ├─ resolve audit run (default: latest audit) and select findings
  │    (default: every confirmed and supported_risk) ─ refusals: no run created
  ├─ probe harness
  ├─ inspect repository ─────────── default: the audit's repository.path;
  │                                  must contain the audited commit
  ├─ apply dirty policy, runs-dir check, require Pruv version 3
  ├─ estimate cost ──────────────── cost.ForVerify; over budget: confirm or refuse
  ├─ create run dir (manifest.verifies links the audit), copy selected findings
  ├─ export read-only snapshot ──── <run>/source; identical digest: no agent runs
  │
  ├─ verification
  │    ├─ relocate cited evidence in the new snapshot
  │    ├─ Pruv, one execution per finding
  │    └─ verify gate (code) ──────────────────── artifacts/verification.json
  │
  ├─ integrity check
  └─ report ────────────── code ─── report/verification.md, report/report.json
```

The audit run is only read. A verify run's task graph is
`verification → report`.

## Packages

| Package | Responsibility |
|---|---|
| `cmd/sift` | Entry point; signal handling (first SIGINT cancels gracefully) |
| `internal/cli` | Cobra commands, exit codes, human/JSON output, the over-budget spend gate |
| `internal/config` | YAML config: defaults, strict parsing, validation, `sift init` template |
| `internal/contract` | Versioned artifact types, strict decoding, validation. The single source of truth |
| `internal/schema` | JSON Schema generation from contract types (for harness and `schemas/`), and validation for harnesses without native schema support |
| `internal/source` | Git inspection, snapshot export and file count, dirty-tree policy, repository fingerprint; a minimal read-only export of an arbitrary revision for `sift ablate --plan` (`ExportRevision`, which SIFT-36 makes writable and mode-preserving) |
| `internal/inventory` | The instruction inventory: the known-location table, the domain-document rule, and the deterministic walk of the snapshot |
| `internal/cost` | Pure pre-run cost model shared by audit, verify, benchmark and ablation (`ForAblation`, ADR 0009 §9): estimate, budget check, display lines labelled with the caller's budget setting (ADR 0007) |
| `internal/storage` | Run directories, atomic artifact writes, run lookup (latest audit run, the verify runs of an audit) |
| `internal/agent` | Agent definition loading (embedded `agents/*.md` or override dir) |
| `internal/harness` | Harness interface, request/result, typed errors |
| `internal/harness/claudecode` | Claude Code adapter (ADR 0002) |
| `internal/harness/kiro` | Kiro CLI adapter: private home, empty workspace, schema validated by Sift (ADR 0005) |
| `internal/harness/internal/proc` | Shared harness subprocess lifecycle: timeout, cancellation, process-group kill |
| `internal/harness/fake` | Deterministic harness for tests |
| `internal/harness/conformance` | Live suite every adapter must pass: isolation, structured output, timeouts, budgets |
| `internal/findings` | Finding IDs, mechanical evidence checks, state transitions, evidence gate; for verify, evidence relocation and the verify gate |
| `internal/audit` | Orchestrator for audit (`Run`) and verify (`Verify`) runs: scheduler, task implementations, retries, run state |
| `internal/report` | Deterministic Markdown reports from persisted artifacts (four audit reports, or `verification.md` for a verify run), and the issue body for one finding |
| `internal/export` | `sift export`: finding fingerprints, target selection (probing `tkt cfg` in the audited repository), Markdown issue documents in `tkt apply` format, tickets created and labelled with the tkt CLI, cross-run ticket reuse from other runs' export indexes (tkt exports serialized per repository), the export index, and links from locations to the audited commit on the repository's `origin` remote (runs of a clean commit only) |
| `internal/ablate` | Experimental `sift ablate` (ADR 0009, in progress): strict YAML parsing of the ablation spec over its defaults; the checks against each base revision's inventory and the cost estimate (`Prepare`, shared by `--plan`); the run that freezes it (`Start`, `Freeze`, `LoadFrozen`) under the ADR 0007 gate, which stops before any agent runs |
| `internal/bench` | Benchmark (ADR 0008, `docs/benchmark.md`): offline, pure scoring (answer keys, fixture loading and digests, observations from a run, matching rules, precision and recall); the live driver (estimate, per-audit budget check, a per-execution budget guard shared by every audit, one `audit.Run` per fixture and trial, interruptible); results files, rescoring, and comparison with the committed baseline. The live run is the `SIFT_BENCH=1` test `TestBenchLive` (`make bench`). `RunPruv` measures Pruv alone on prepared true and false claims, replaying discovery and the reviewers (`TestBenchPruv`, `make bench-pruv`) |

There is only one interface that real code substitutes:
`harness.Harness` (Claude Code or Kiro in production, the fake in tests).

## Contracts

All artifacts carry `kind`, `schema_version` (currently 1), and `run_id`.
They are written only after `Validate()` passes, and read with strict
decoding (unknown fields rejected) plus validation. Agent outputs pass the
same strict decode before Sift accepts them, even though the harness also
enforces the JSON Schema.

| Contract | Type | File |
|---|---|---|
| Audit manifest | `Manifest` | `manifest.json` |
| Frozen ablation spec | `AblationSpec` as the user's YAML bytes, hashed in `Manifest.ablation` (`AblationRun`) | `ablation/spec.yaml` |
| Instruction inventory | `InstructionInventory` of `InstructionFile`, with `InstructionTotal` per kind and `InventorySkip` per skipped symlink or submodule | `artifacts/instruction-inventory.json` |
| System discovery context | `Discovery` (wraps the agent's `DiscoveryReport`) | `artifacts/discovery.json` |
| Review plan | `ReviewPlan` | `artifacts/review-plan.json` |
| Reviewer output | `Review` (wraps `ReviewReport`) | `artifacts/review-<agent>.json` |
| Candidate findings | `FindingSet` of `Finding` | `artifacts/candidates.json` |
| Validation decisions | `DecisionSet` of `DecisionRecord` (wraps Pruv's `ValidationDecision`) | `artifacts/decisions.json` |
| Final findings | `FindingSet` | `artifacts/findings.json` |
| Verify outcomes | `VerificationSet` of `VerificationRecord` (wraps Pruv's `ValidationDecision`) | `artifacts/verification.json` |
| Agent execution result | `ExecutionResult` | `executions/<task>/…/attempt-N/result.json` |
| Report metadata | `ReportMeta` | `report/report.json` |
| Export index | `ExportIndex` of `ExportEntry` (one per finding and target; a Markdown entry records its file, a tkt entry its ticket key, whether it is labelled, and the run it was reused from, or that a create is pending) | `export/index.json` |

`artifacts/findings.json` is the canonical record of final finding states.
Reports, `sift findings`, and `sift status` read it. Validation writes it
once all findings have been attempted. A run whose validation did not
finish (interrupted, or still running) has no `findings.json`. Its states
are derived from `candidates.json` and the decisions recorded so far, and
any finding without a decision is `unvalidated`.

A verify run's manifest has `verifies` (`VerifyTarget`: the audit run, its
revision and snapshot digest, the selected finding IDs, and the SHA-256 of
its `findings.json`); it is absent on audit runs. The verify run's
`findings.json` holds the selected findings copied unchanged, with their
states at the audit, and `verification.json` is the canonical outcome
record. A selected finding without a record is `unverified`. The link from
an audit run to its verify runs is derived by scanning manifests, never
stored.

The ablation spec (`AblationSpec`, kind `ablation_spec`, ADR 0009) is the
one contract a person writes. It is YAML with no `run_id`, decoded through
the same Go types (`yaml` tags match the `json` ones) with unknown fields
rejected, and its schema is `schemas/ablation-spec.schema.json`.
`sift ablate` copies the user's exact bytes to `ablation/spec.yaml`
(read-only, owner-only, never replaced) and records their SHA-256 in the manifest's
`ablation` section (`AblationRun`) before anything executes.
`ablate.LoadFrozen` is the only spec reader for later stages: it refuses a
copy whose hash differs from the recorded one, so editing the original, or
the copy, cannot change a run. Ablation runs are never picked as the
latest audit.

Published JSON Schemas live in `schemas/`, generated from the Go types (`make
schemas`). A test fails if they drift.

## Instruction inventory

The `inventory` task lists the snapshot's agent-facing files in code, so
later stages work from a fixed list rather than whatever an agent finds.
It reads the snapshot as data; audit agents still never load these files
as instructions (ADR 0002, ADR 0005).

| Pattern (first match wins) | Kind | Auto-loaded |
|---|---|---|
| `AGENTS.md`, `CLAUDE.md`, `.claude/CLAUDE.md`, `GEMINI.md` | `root_instructions` | yes |
| `**/AGENTS.md`, `**/CLAUDE.md`, `**/GEMINI.md` | `nested_instructions` | yes |
| `.claude/skills/**/SKILL.md`, `.claude/commands/**`, `.claude/agents/**` | `skill` | no, opened on demand |
| `.cursorrules`, `.cursor/rules/**`, `.kiro/steering/**`, `.github/copilot-instructions.md`, `.windsurfrules` | `rule` | yes |
| `docs/**/*.md`, `*.markdown`, `*.mdx` that pass the domain-document rule | `domain_doc` | no, opened on demand |

The table is `inventory.Locations`. **Domain-document rule:** a Markdown
file under the root `docs/` is an architecture, design, spec, or ADR
document when its path below `docs/` (directory names and the file name
without extension) or its title (the first `# ` heading outside a fenced
code block) contains one of the words architecture, architectural, design,
designs, spec, specs, specification, specifications, adr, adrs, decision,
decisions. Words are runs of letters and digits, compared case-insensitively.

Per file the inventory records the path, kind, matched pattern, whether it
is auto-loaded, its size, and for text its lines and approximate tokens
(`ceil(bytes / 4)`, recorded as `token_estimator`). A file over
`max_file_bytes` (1 MiB) is recorded as `oversized` without being opened;
one with a NUL byte or invalid UTF-8 is recorded as `binary` and not
counted. A document whose path does not mark it is left out when its title
can't be read for either reason. Totals are kept per kind and count each
path, so a file reached through an in-snapshot symlink counts twice.

Snapshot export drops symlinks and submodules
(`repository.skipped_paths`), so a common `CLAUDE.md -> AGENTS.md` link
is absent from the snapshot. The inventory reports each dropped path that
could hide agent-facing files (it matches a location, or could be a
directory on the way to or inside a root-anchored one such as
`.claude/skills`) as skipped, `symlink_not_exported` or
`submodule_not_exported`, with a run warning. Export never creates
symlinks, so the remaining reasons are defensive, for snapshots made
otherwise: a symlink in the snapshot is never followed into a directory
(`symlink_directory`), and one that resolves outside the snapshot or
nowhere is skipped the same way.

The output is sorted and carries no timestamps. For the same snapshot
digest and the same `repository.skipped_paths` (the digest covers only
exported files) it is identical byte for byte, apart from `run_id`. An
empty inventory is a valid result and is still written.

## Finding lifecycle

```text
reviewer draft ──► candidate ──(Pruv + gate)──► confirmed | supported_risk
                                                | needs_investigation
                                                | rejected | unvalidated
```

- Sift assigns IDs (`ARCH-001`, `CORR-001`) and the source revision.
  Agents can't choose them. Each reviewer's ID prefix comes from the
  reviewer registry, `contract.Reviewers`.
- To add a reviewer: add it to `contract.Reviewers`, add
  `agents/<name>.md`, and list it in the `sift init` config template.
  Config validation, the category enum, and ID prefixes follow from the
  registry, and tests fail if the agent file or template entry is missing.
  A reviewer marked `OptIn` is valid in configuration but left out of the
  default `audit.reviewers`: `instructions` and `testing`. The
  benchmark measures every registered reviewer, an opt-in one only on
  fixtures whose key scores it (`fixtureConfig`).
- A `testing` finding claims that no test checks some behavior. The gap
  itself cannot be quoted, so the finding cites the unchecked code (or the
  test that cannot fail) and says in the evidence what was searched. The
  mechanical checks cover only those citations; whether a test exists
  elsewhere is for Pruv to decide.
- Every source evidence item is checked against the snapshot: verified,
  relocated (excerpt found at other lines), mismatch, missing_file,
  invalid_range. Execution evidence is `not_verifiable`, because agents
  can't run commands under the MVP policy.
- Every finding location is checked too: the file must exist and the line
  range must lie within it (verified, missing_file, invalid_range).
- The gate (ADR 0003) has the final say. A validator `accept` becomes
  `confirmed` (defect) or `supported_risk` (risk) only if at least one cited
  evidence item is verified, none is contradicted, and every location
  exists. Otherwise the finding is `needs_investigation`.
- A finding about agent-facing text (category `instructions`, and no
  other) must carry an `instruction` claim: `restates_code` (delete),
  `enforceable` (convert, then delete the prose; names a `mechanism` and a
  `sketch`), `contradicted` (fix or delete), or `judgment` (keep only if
  concise; records `bytes` and optional `tightened` wording). The class
  maps to the existing finding kind, so the gate needs no special case:
  `contradicted` is a defect (accepted → `confirmed`) and every other
  class is a risk (accepted → `supported_risk`); see
  `InstructionClass.Kind`. Pruv must classify an accepted instruction
  finding by it (`ValidationDecision.CheckInstruction`); any other
  classification is invalid output and is retried with feedback, like a
  claim from a reviewer of another category. Pruv rejects a claim whose
  class is wrong (for `restates_code`, when the cited code does not
  really encode it). A `judgment` finding is about length or
  duplication, not the rule, so verification resolves it once the text
  is tightened or deduplicated, though the rule and class remain. Its
  citations are
  ordinary source evidence marked `cites: instruction` or `cites: code`,
  checked like any other. Every class cites the instruction lines; every
  class but `judgment` also cites the code that restates, could enforce,
  or contradicts them. Validation rejects a claim missing those
  citations, a claim or a `cites` tag on any other finding, and `cites`
  in a validator's additional evidence.
- A finding whose validation failed is `unvalidated`, never accepted.
- Candidates are never modified. The final state is derived once, from
  candidates plus decision records (`findings.Merge`), and stored in
  `findings.json`. If validation did not finish, the report derives it the
  same way from the decisions recorded so far, so the run still reports
  correctly.
- Final states never change after the run. `sift verify` re-checks
  findings at a later revision in a new run linked to the original, and
  records outcomes there (`fixed`, `still_present`, `cannot_tell`,
  `unverified`); see [ADR 0006](decisions/0006-verify-runs.md).

## Run status

| Status | Meaning | `sift audit` / `sift verify` exit |
|---|---|---|
| `completed` | Every task succeeded or skipped itself with nothing to do, such as `review-instructions` with no agent-facing files (verify: every finding has an outcome other than `unverified`) | 0 |
| `partial` | Audit: discovery succeeded, some later task failed. Verify: a Pruv execution failed, so some findings are `unverified`. Report marked partial | 2 |
| `failed` | Audit: discovery failed. Verify: every finding is `unverified`. Either: orchestration or reporting failed | 1 |
| `interrupted` | Canceled (SIGINT/SIGTERM); completed work and a partial report are kept | 130 |
| `running` | In progress. `sift status` reports `interrupted` if the recorded PID is gone | n/a |

## Error handling

| Failure | Handling |
|---|---|
| Harness missing, or missing a required flag | `Probe` fails; no run is created |
| Cost estimate over `cost.budget_usd` | Confirmed at a prompt (stdin and stderr both terminals) or with `--yes`; otherwise exit 1 and no run is created (ADR 0007) |
| Harness binary missing, not executable or (on unix) not a program when an agent starts | Not retried; the task fails |
| Agent process failure, including a transient start failure (EAGAIN, ENOMEM, EMFILE) | Retried (`agents.retries`, default 1); then the task fails |
| Invalid structured output | Retried with the validation error appended to the prompt; then the task fails |
| Timeout, budget exhausted, cancellation | Not retried; task fails or is interrupted |
| Pruv fails for a finding | That finding is `unvalidated`; the others continue; validation fails; run is `partial` |
| Missing or invalid artifact | Strict read error naming the file and run |
| Incomplete discovery | Warning plus report limitation; the review proceeds |
| Process killed | Atomic writes leave complete artifacts; `sift status` detects the dead PID; `sift report --regenerate` rebuilds reports |
| Out-of-scope tool call | Denied by the harness, counted per execution, and recorded as a warning |

## Testing

- Unit tests cover config, contracts, schema generation, evidence checks,
  the gate, state transitions, the scheduler, storage, snapshots, agent
  loading, and the Claude adapter. The adapter runs against a scripted fake
  `claude` binary, including timeout, process-group kill, and cancellation.
- Orchestrator and CLI tests use `harness/fake` with a fixture repository
  that has a real defect, a finding citing fabricated code (which the gate
  must catch), and a finding Pruv rejects. They cover the failure paths:
  reviewer failure, discovery failure, invalid output, Pruv failure,
  interruption, dirty tree, and misconfigured storage.
- `make e2e` runs a live audit of the fixture repository (`SIFT_E2E=1`)
  through each harness in `SIFT_E2E_HARNESS` (default `claude-code`; e.g.
  `claude-code,kiro`). It checks the planted defect is found and confirmed,
  every cited path is repository-relative, the run records its harness and
  unenforced guarantees, and the repository is unchanged. It is skipped by
  default.
- `make conformance` runs the harness conformance suite live
  (`SIFT_CONFORMANCE=1`). Each check runs the adapter in a hostile sandbox
  (planted instruction files, hooks, and MCP configs; a secret outside the
  snapshot; a secret environment variable) and passes only on hard evidence:
  no file changed, no secret in the output, no process left running, and the
  right error kind. The suite's own tests inject each violation into a
  scripted harness to prove it is caught.

## Known risks and limits

- **Isolation is enforced by the harness, not the OS.** See ADR 0002 for
  what is and isn't guaranteed.
- **Prompt injection:** agents read repository content. The evidence gate
  limits what injected text can achieve: it can't make a fabricated
  citation pass. It can still mislead analysis.
- **LLM nondeterminism:** runs aren't bit-reproducible. Reproducibility
  means every input (snapshot, digest, config, agent versions, harness
  version, prompts) and every output is recorded, so a result can be
  examined and re-checked.
- **Cost scales with findings and files:** one Pruv execution per finding,
  and reviewer cost grows with the snapshot. Before a run is created, Sift
  estimates its cost from configured rates (`internal/cost`, ADR 0007) and
  records the estimate and the actual reported spend in the manifest's
  `cost` field. The CLI prints the estimate and, when its high end exceeds
  `cost.budget_usd`, asks when stdin and stderr are both terminals and
  otherwise refuses, unless `--yes` is given. The rates are guesses until calibrated against those
  records, and retries are not modelled. The number of Pruv executions is
  bounded by `max_findings_per_reviewer`; each execution by
  `agents.max_budget_usd` (not enforceable on Kiro, ADR 0005).
  Instruction findings share that cap, with no separate one: a long
  AGENTS.md can hold more claims than the cap, so the Instructions
  reviewer reports the costliest first (contradicted, then restated and
  enforceable by size, then judgment calls worth tightening) and lists
  what it left out. Enabling it adds one reviewer execution and up to
  `max_findings_per_reviewer` Pruv executions to the estimate, even when
  the snapshot turns out to have no instruction files. Enabling the
  Testing reviewer adds the same: one Pruv execution per finding, under
  the same cap.
- **Not implemented yet:** additional reviewers (performance, security,
  …), resuming an interrupted run, and execution evidence
  (would need a sandboxed command policy).
