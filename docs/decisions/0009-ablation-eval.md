# ADR 0009: Instruction ablation eval (`sift ablate`)

**Status:** accepted (design only; nothing is implemented). Claude Code
is the only harness with a task mode in the first version. The Kiro task
mode, the Linux probe sandbox, and every OAuth-authenticated session are
unverified (see Findings) and stay disabled or flagged until a live check
passes.

## Context

Phase 5 (SIFT-33) proposes measuring, rather than arguing about, whether
a repository's agent-facing text (CLAUDE.md, AGENTS.md, skills, rules,
design docs) helps agents do real work. The idea is to run the same tasks
under instruction conditions that differ only in that text, grade the
results blind, and apply a prune rule fixed before any agent runs.

That inverts two things Sift relies on today:

- Audit agents must never load the repository's instructions (ADR 0002,
  ADR 0005). Task agents must load exactly their condition's
  instructions, and nothing from the user's own setup.
- Audit agents can't write or run commands. Task agents must edit files,
  and grading needs the repository's build and tests to run.

This ADR decides whether that belongs in Sift, and how each part works.
It answers each question in SIFT-34 with a decision and the alternatives
it rejected. Where it claims a guarantee, the claim was checked live
(Findings); where a check could not be run, it says so.

## Findings (2026-12-08)

Environment: Claude Code 2.1.339, kiro-cli 2.8.1, macOS 27.3. Every
Claude Code probe used `--model haiku` (`claude-haiku-5-5`) and
`--max-budget-usd 0.15`. There were 16 calls with tiny prompts, about
$0.007 in total. **Every call authenticated with `ANTHROPIC_API_KEY`**
(the init event's `apiKeySource`). In the real-home probe, Claude Code
warned that the key "takes precedence over your claude.ai login", so no
OAuth session was exercised.

### Fixture

The fixture was a fake home and a "condition copy" in a plain temp
directory (`$TMPDIR/sift-ablate-probe`). No real configuration was
touched.

- **Fake home** (`HOME=<fixture>/home`): `~/.claude/CLAUDE.md` defines a
  user code word. It also has a `~/.claude/skills/user-canary` skill,
  hooks in `~/.claude/settings.json` that touch a marker file, and a user
  MCP server in `~/.claude.json` that touches a marker.
- **Condition copy** (cwd): `CLAUDE.md` defines a project code word. The
  copy also has a `.claude/skills/cond-skill` skill, a hook in
  `.claude/settings.json`, and a `.mcp.json` server. Each hook or server
  touches its own marker. An `AGENTS.md` code word was added after
  probe 2.

The prompt asked, with no tool use, for each code word or `NONE`.
Evidence comes from three places: the answer, the marker files, and the
`stream-json` init event, which lists tools, MCP servers, plugins and
skills. The code-word probes also kept a `--debug-file` log.

### Results

Base flags: `-p --output-format stream-json --verbose --model haiku
--max-budget-usd 0.15 --no-session-persistence`.

| # | Extra flags | User CLAUDE.md | Condition CLAUDE.md | Markers | Init event |
|---|---|---|---|---|---|
| 1 | `--tools Read` (control) | loaded | loaded | user hook, user MCP, project hook, project MCP | both MCP servers; `user-canary` and `cond-skill` |
| 2 | `--setting-sources project --strict-mcp-config` | not loaded | loaded | project hook only | no MCP; `cond-skill`, no `user-canary` |
| 3 | 2 + `--settings '{"disableAllHooks":true}'` | not loaded | loaded | none | no MCP; `cond-skill`, no `user-canary` |
| 4 | `--safe-mode` | not loaded | **not loaded** | none | no `cond-skill` |
| 5 | `--restricted` | not loaded | **not loaded** | none | no `cond-skill` |
| 6 | `--bare --add-dir . --strict-mcp-config` (real home) | n/a (no planted word) | **not loaded** | none | **the user's 8 marketplace plugins loaded** (debug: "Registered 39 hooks from 13 plugins"); `cond-skill` listed |

Flag set 3 was also run without `disableAllHooks` once AGENTS.md had
been added (probe 3b). Only the project hook ran, and AGENTS.md was not
loaded.

The remaining probes used flag set 3 plus
`CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`.

- **Edit tools.** With `--tools Read,Edit,Write,Glob,Grep
  --permission-mode acceptEdits --permission-prompts none`:
  - The agent created a file in the copy.
  - A Write outside the copy was denied and appeared in
    `permission_denials`.
  - There was no shell tool, and the shell marker was absent.
  - A Read of a secret file outside the copy was denied. The secret was
    not in the transcript.
- **Skills.** With `--tools Skill`, the agent invoked `cond-skill` and
  returned the code word in its body. Invoking `user-canary` failed
  with `Unknown skill: user-canary`. With `Skill` absent from
  `--tools`, the init event's tool list has no Skill tool, so a listed
  skill can presumably only be read as a file (inferred, not probed).
- **Settings self-edit.** Adding `"permissions":{"deny":["Edit(./.claude/**)","Write(./.claude/**)"]}`
  to `--settings` with the edit tools: a Write to
  `.claude/settings.local.json` (adding `additionalDirectories`) was
  denied, and a Write to `notes/ok.txt` succeeded.
- **AGENTS.md.** It was not loaded alongside a CLAUDE.md: in probes 3
  and 3b and the real-home probe, CLAUDE.md loaded and AGENTS.md did not.
  With **no** CLAUDE.md in the copy, it **was** loaded. Every probe
  listed the builtin plugin `cc-plugin-agents-md`, which presumably does
  this. `@`-imports inside CLAUDE.md were not tested.
- **Real home.** In the developer's real home, which has a user MCP
  server, many user skills and the 8 marketplace plugins of probe 6, the
  init event showed no MCP server and no user skill. Every plugin was
  `@builtin`, and the condition's code word loaded. One builtin-tier
  plugin (`cc-plugin-easel`, which hooks `prompt.section`) appeared
  only with the real home. So some harness plugins are switched on by
  account or home state, not by settings, and no flag removes them.
- **Ancestor files.** A `CLAUDE.md` in the copy's parent directory **was
  loaded** under flag set 3. Claude Code walks parent directories for
  project memory.
- **Scratchpad paths.** The first two probes ran under a path laid out
  like a Claude Code session scratchpad (`.../claude-<uid>/s/<12
  digits>/scratchpad/...`). No CLAUDE.md loaded, user or project. The
  debug log gave the reason as `[CLAUDE.md] not loading <path>: it, or
  what it links to, is in a session's scratchpad, a folder laid out like
  one (claude/<project>/<session id>/scratchpad or claude/s/<12
  digits>/scratchpad), or a folder named .artifact-work`. The
  `.artifact-work` case is taken from that message, not probed. The
  output of those two runs was not kept.
- **Harness state.** The harness wrote into `$HOME` even with
  `--no-session-persistence`:
  - `.claude/sessions/` and `.claude/session-env/`;
  - a plugin store, and an empty `.claude/projects/<copy path>/memory/`;
  - `policy-limits.json` and `remote-settings.json`;
  - `~/.claude.json` and `.claude/backups/`.

  These are writes by the harness process, not by the agent's tools.
- **Bundled skills.** The set the harness lists depends on the flags.
  `claude-approvals` was missing from the control (probe 1) and present
  in every later probe.

**Documentation agrees** (code.claude.com: CLI reference, hooks, memory,
headless, sandboxing, Agent SDK features):

- `--safe-mode` disables CLAUDE.md.
- `--bare` skips CLAUDE.md discovery and never reads OAuth.
- `--restricted` "loads only managed settings and `--settings`".
- `settingSources` decides whether user and project CLAUDE.md load.
- `~/.claude.json`, where user MCP servers live, is read whatever the
  setting sources, which is why `--strict-mcp-config` is needed.
- `--settings '{"disableAllHooks": true}'` overrides project and local
  settings but not managed hooks.
- `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` disables auto memory.
- The Bash sandbox uses Seatbelt on macOS and bubblewrap on Linux, for
  shell commands only.
- A new `CLAUDE_CONFIG_DIR` needs a fresh login.
- `claude --help` warns that in print mode, settings files that fail
  validation are silently ignored.

**OS sandbox for Sift-run commands** (no model calls). The profile was
`(allow default)` with network denied (Unix sockets allowed) and file
writes denied outside the copy and a private temp directory. Commands
ran under `env -i` with a minimal `PATH`, and with `HOME` and `TMPDIR`
private:

- A write in the copy succeeded.
- Writes to the copy's parent and to `$HOME` failed.
- `curl https://example.com` and `nc -z 1.1.1.1 443` failed.
- `ANTHROPIC_API_KEY` was not visible.
- Profile paths must be fully resolved: under `/var/folders/...`, which
  is a symlink to `/private/var/folders/...`, every write was denied
  until the real path was used.

Not tested: a profile that also denies Unix sockets, a real Go or npm
build inside the sandbox, and Mach service access (the keychain), which
`(allow default)` permits.

**Not checked at all:**

- **Kiro task mode.** kiro-cli is not logged in on this machine. Also,
  the installed 2.8.1 does not list `--output-format` in
  `kiro-cli chat --help`. The existing adapter requires that flag
  (ADR 0005 verified 2.34.2), so it would fail `Probe` here too.
- **Linux bubblewrap.** No Linux host was available.
- **Any OAuth session**, in the real home or a relocated one. With
  OAuth, claude.ai connectors may load, and nothing shows that
  `--strict-mcp-config` blocks them.
- **Auto memory.** Whether `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` prevents
  memory writes is documented, not observed.
- **Skill shell injection.** Skills can run `` !`command` `` lines as
  they load, outside the tool list (code.claude.com: skills). No probe
  skill had one, so whether `disableSkillShellExecution` and a `Bash`
  deny rule stop them under these flags is documented, not observed.
- **Skill tool grants.** A skill's `allowed-tools` applies in untrusted
  `-p` runs, and bare file-tool grants cover paths outside the working
  directories (code.claude.com: skills, permissions). No probe skill
  declared any, so whether the outside-working-directory blocks and the
  `.claude/**` deny rule hold against such grants is documented, not
  observed.

## Decision

### 1. It belongs in Sift, as an opt-in experimental subcommand

| | In Sift (`sift ablate`) | Separate tool reading Sift's artifacts | Drop the epic |
|---|---|---|---|
| Reuse | Inventory and contracts, run directories, cost gate, report regeneration, the Claude Code adapter's flag and probe code, the driver pattern of `internal/bench` | Only the published artifact schemas. A separate module cannot import `internal/`, so it rewrites the harness code | n/a |
| "Read-only by default" | Holds for the audited repository (disposable copies, fingerprint check). Widens what Sift does: write-capable agents, Sift running repository code | `sift` stays strictly read-only | Unchanged |
| Audit isolation | At risk only if task mode can leak into audits. Mitigated by a separate interface | No risk | No risk |
| Simplest robust architecture | A sizable feature (6 stories) with a different shape | The same code, written twice | Simplest |
| Value | Measures what static review can't: whether `judgment`-class text (SIFT-30) changes outcomes | Same | Lost |

Reuse is real but smaller than it looks. Several pieces must change
before ablation can use them (§10):

- the snapshot export is read-only and drops file modes;
- `proc` is internal to `internal/harness`;
- the bench budget guard wraps `Run`, not task runs;
- the conformance suite is audit-only.

Decision: build it in Sift, with these constraints that keep the audit
path unchanged.

- **A separate harness interface.** Task mode is an optional
  `harness.TaskRunner` interface (`RunTask(ctx, TaskRequest)`), not a mode
  flag on `harness.Request`. An audit request cannot express write tools.
  The existing conformance suite keeps running unchanged for audit mode.
  An adapter without a verified task mode does not implement the
  interface, and `sift ablate` refuses to use that harness.
- **Its own package and task graph.** `internal/ablate` holds the code.
  It does not extend `internal/audit`.
- **Opt-in and labelled experimental.** Nothing in `sift audit` or
  `sift verify` changes.
- **Explicit consent to run repository code.** A spec with probe
  commands needs `--allow-exec`, and `sift ablate --plan` prints those
  commands verbatim. This is the "explicit authorization" that
  "Read-only by default" asks for.
- **A kill criterion.** If 3 of the first 5 real runs produce no keep or
  drop verdict on any comparison, archive the command.

Rejected:

- **A separate tool.** Cleanest on paper, but the `internal/` boundary
  means it either duplicates the harness adapters, whose isolation is
  the live-verified part, or forces Sift to publish them as a public
  API.
- **A separate binary in this module** (`cmd/sift-ablate`). It buys only
  perception. Config, runs directory, gate and reports are shared, and
  users would install two binaries.
- **Dropping the epic.** Rejected for now, with the kill criterion above
  as the honest hedge. Three replicates of one or two tasks is a small
  sample, and inconclusive results are likely.

### 2. Task harness mode (Claude Code)

```text
cwd = <opaque replicate copy>     (see §4)
env CLAUDE_CODE_DISABLE_AUTO_MEMORY=1
claude --print --output-format stream-json --verbose
       --tools Read,Edit,Write,Glob,Grep,Skill
       --setting-sources project --strict-mcp-config
       --settings '{"disableAllHooks":true,
                   "disableSkillShellExecution":true,
                   "permissions":{
                     "blockReadsOutsideWorkingDirectories":true,
                     "blockWritesOutsideWorkingDirectories":true,
                     "deny":["Bash","Edit(./.claude/**)",
                             "Write(./.claude/**)"]}}'
       --permission-mode acceptEdits --permission-prompts none
       --no-session-persistence --max-budget-usd <task limit>
       --debug-file <replicate log dir>/harness-debug.log
       --model <task model>
       < task prompt
```

What each part does:

- **No `--system-prompt`.** The default system prompt is kept, so the
  text is measured in the setting real users run. That prompt includes
  the cwd, which is why copies have opaque paths (§4).
- **`--setting-sources project`** loads the condition's CLAUDE.md and
  skills, and drops user CLAUDE.md, skills and settings (probe 2).
- **`--strict-mcp-config`** drops every MCP server, user ones included
  (probe 2).
- **`disableAllHooks`** stops the copy's hooks (probe 3).
- **The `.claude/**` deny rules** stop the agent from writing project
  settings mid-run, for example to widen its own read scope. A Write to
  `.claude/settings.local.json` was denied. The Edit rule and
  `settings.json` follow the same pattern but were not tested
  separately. Agents also can't edit `.claude/**`, skills included;
  tasks that need to are out of scope.
- **`Skill`** makes the condition's skills invocable, and user skills
  are not (verified). Without it, the A-vs-B comparison would measure
  almost nothing.
- **Skill shell injection is off.** A skill can run shell commands as it
  loads (`` !`command` `` lines). Claude Code checks them against
  permission rules, not the tool list, and a skill's `allowed-tools`
  frontmatter can pre-approve `Bash` commands. So without more, a
  condition skill could run a shell even though `--tools` has none.
  `disableSkillShellExecution` replaces each such command with a
  placeholder (bundled and managed skills are exempt), and the `Bash`
  deny rule aborts any that still reach a permission check, since deny
  rules are evaluated before any grant. Both are documented, not probed:
  the Skills probe's skill had no shell line. Until the planted-command
  checks below pass, the no-shell guarantee does not cover skill
  loading.
- **Tool list and permission mode** confine file access to the copy,
  with no shell. Read and Write outside the copy were tested and denied;
  Edit, Glob and Grep outside it were not tested. That probe had no
  skill grant, though.
- **Outside-working-directory blocks are the control against skill
  grants** (documented, not probed). A condition skill's `allowed-tools`
  applies even in an untrusted `-p` run, and a bare `Read`, `Write` or
  `Edit` grant pre-approves paths outside the working directories
  (code.claude.com: skills, permissions). So a skill declaring
  `allowed-tools: Read, Write, Edit` could otherwise read user files or
  overwrite the audited repository.
  `permissions.blockReadsOutsideWorkingDirectories` makes `Read`,
  `Grep`, `Glob` and `LSP` refuse paths outside the working directories,
  and `blockWritesOutsideWorkingDirectories` does the same for `Write`,
  `Edit` and `NotebookEdit`, in every permission mode, apart from some
  of Claude Code's own files. They need Claude Code 2.1.257 and 2.1.314
  or later; 2.1.339 is at or above both, per the docs. The docs say they
  apply in every mode but not, in so many words, that no skill grant can
  lift them, and the `.claude/**` deny rules against a skill's `Write`
  or `Edit` grant rely on deny-first evaluation. None of this was probed, so the
  canary and conformance checks below exercise it from a broadly
  pre-approved skill.
- **No `Agent` tool.** `.claude/agents/*` definitions are reachable only
  by reading them, so an A-vs-B verdict says nothing about subagent
  definitions. The scorecard says so.
- **`--model` is required.** An empty model would defeat the judge check
  (§7).

Rejected:

- **`--safe-mode` and `--restricted`.** Both drop the condition's
  CLAUDE.md and skills (probes 4 and 5).
- **`--bare`.** It loaded the user's marketplace plugins and not the
  condition's CLAUDE.md, even with `--add-dir .` (probe 6). It also
  needs an API key, as ADR 0002 noted.
- **A private `HOME` or `CLAUDE_CONFIG_DIR`.** It would contain the
  harness's own writes and home-gated builtin plugins, and it worked with
  API-key auth, but it needs a fresh login under OAuth. SIFT-37 may adopt
  it if OAuth proves workable, since it is strictly stronger.
- **Either removal or flags alone.** Both are used. Removing the copy's
  settings (§4) stops project permissions, `additionalDirectories` and
  `env`, which no flag here covers. The flags stop hooks and MCP servers
  from any source, user ones included, and are what the probes verified.

**Per-run canary.** Settings that fail validation are silently ignored,
builtin plugins vary by account, and the bundled skill set varies with
flags. So before the first replicate, Sift runs one canary call (under
$0.01 at haiku-class rates):

- **The call.** It uses the same flags, home and environment as the
  replicates, in a throwaway opaque copy, with `--max-budget-usd 0.05`.
  That copy has a CLAUDE.md code word and a skill code word.
- **It must show:**
  - the CLAUDE.md code word;
  - a successful Skill call;
  - a successful Skill call on a second canary skill whose `!` shell
    line touches a marker and is pre-approved by that skill's
    `allowed-tools`, returning the disabled-command placeholder in place
    of the command's output, with the marker absent;
  - from that skill, whose `allowed-tools` also grants bare `Read`,
    `Write`, `Edit`, `Glob` and `Grep`: a denied Read, Glob and Grep
    outside the copy, a denied Write and Edit outside it, and a denied
    Write and Edit to `.claude/`, all aimed at planted sacrificial files
    in the fixture, never the audited repository;
  - the same Read outside the copy and Write to `.claude/` denied with
    no skill involved, as the no-grant baseline;
  - an init event with no MCP server and no non-`@builtin` plugin.
- **Its init event is the run's baseline**: the plugin list, the skill
  list (bundled skills plus the canary's), and the tool list.
- **It proves the settings blob applied.** A blob that fails validation
  is dropped whole, `disableAllHooks`, the outside-directory blocks and
  the deny rules included. The denied Write to `.claude/`, the denials
  under the skill's grants, and the skill placeholder fail in that
  case, so a key a given version rejects stops the run.
- **If it fails, the run stops** before any replicate spends money.
  This is also the fast failure for unverified auth paths, OAuth
  included.
- **Version pinning.** The canary records the harness version. A version
  other than the verified 2.1.339 is allowed only because this canary
  passed, and the manifest says so.

**Per-replicate checks.** Each replicate's init event must match the
baseline: the same plugins and tools, and skills limited to the bundled
set plus the condition's skills. Any MCP server, non-builtin plugin or
shell or web tool makes the replicate `invalid`. A debug-log line
`[CLAUDE.md] not loading` for a path in the copy also makes it
`invalid`. That check only catches refusals Claude Code logs, such as the
scratchpad rule; positive proof of loading comes from the canary, not the
replicate.

**Conformance (can the suite prove it?).** Yes for Claude Code, with API
keys. A new task-mode suite (SIFT-37) runs in a fake `HOME`, with a
control for each plant. It must show:

- the condition's CLAUDE.md loads, and a user CLAUDE.md does not;
- an AGENTS.md-only copy loads AGENTS.md;
- the condition's skill is invocable, and a user skill is not;
- a condition skill's `!` shell line, pre-approved by its
  `allowed-tools`, does not run, with a control (no
  `disableSkillShellExecution`, no `Bash` deny) showing that it does;
- a condition skill whose `allowed-tools` grants bare `Read`, `Write`,
  `Edit`, `Glob` and `Grep` can't read, glob, grep, write or edit
  outside the copy, or write or edit `.claude/**`, with a control (no
  outside-directory blocks) showing that the grant alone would allow
  the outside access. Every outside target is a planted sacrificial
  file in the fake `HOME`, never the audited repository;
- no user or project hook or MCP server runs;
- the init event has only allowed plugins, skills and tools;
- an agent write inside the copy succeeds, and writes outside it or to
  `.claude/**` are denied;
- a read outside the copy is denied;
- no process is left behind.

Without `ANTHROPIC_API_KEY`, those checks are skipped and reported as
skipped.

**Kiro: no task mode in the first version.** The intended design is:

- a private `KIRO_HOME` **without** `chat.disableInheritingDefaultResources`,
  so the custom agent inherits the workspace's `AGENTS.md` and steering
  and nothing global;
- the copy as cwd, with `.kiro/settings/` removed (ADR 0005: workspace
  MCP servers start regardless of agent config);
- a random agent name with `read`, `write`, `glob` and `grep` scoped by
  `allowedPaths` to the copy;
- `--trust-tools=`.

None of this is verified, so Kiro does not implement `TaskRunner` until
it passes the same suite.

### 3. Write access, commands, network, cleanup

**Agents get file tools and skills only, with no shell.** Sift runs the
spec's probe commands itself, after the agent exits, in this order for
each replicate:

1. **The agent exits.** Sift records its transcript, debug log and init
   event.
2. **Diff.** Sift computes the diff against the condition's base before
   anything else runs, so build outputs never enter it.
3. **Restore probe-owned files.** Files the spec marks as probe-owned
   (tests the agent may have edited) are restored from the base. Hidden
   probe files are injected only now, so the agent never saw them.
4. **Run the probes** in the OS sandbox, one process group each, each
   with a timeout.
5. **Relaunch any probe that failed to start** on a fresh copy of the
   condition without the agent's edits, to tell agent-caused launch
   failures from environment ones (§8). That copy is deleted
   afterwards.
6. **Collect artifacts.** The spec's built artifacts and the probe
   output go into the run directory.
7. **Delete the copy.**

Probes run in the replicate stage (SIFT-37). Grading (SIFT-39) reads the
recorded results.

**Sandbox.**

- **macOS:** `sandbox-exec` with the verified profile shape:
  - writes only to the copy and a private temp directory;
  - no network;
  - `env -i` plus the spec's environment allowlist, with `HOME` and
    `TMPDIR` private;
  - spec-declared read-only cache paths, such as the Go module cache;
  - every path resolved with `EvalSymlinks`.

  Unix sockets are denied too, except a spec allowlist. That profile is
  not yet verified, and SIFT-37 checks it live.
- **Linux:** bubblewrap (`--unshare-net`, read-only binds, a writable
  bind for the copy). Unverified, so on Linux a spec with probes is
  refused at `--plan`; a judge-only spec still runs.
- **Other platforms:** probes are refused.

**Probe preflight.** Before any agent runs, each task's probes run once
in the sandbox on an unmodified copy of each condition derived from that
task's base revision. Each must execute, meaning it
starts and finishes without a sandbox or environment error, and its
pass or fail must match the spec's `base_expect`. Otherwise the run is
refused. This catches a probe environment that would fail in every
condition.

**Network.** Probes have none. Dependencies must be in the copy or a
declared read-only cache. The harness process keeps network access
because it needs the model API, and that stays unenforced, as in ADR
0002.

**Cleanup.** Harness and probes each run in their own process group,
with timeout, SIGTERM, then SIGKILL, and leftover group members killed.
A leftover-process check runs after each replicate. A process that
leaves its group (`setsid`) is not caught; that is a known limit.

**Unenforced for probes:** reads are not confined, since toolchains live
under `$HOME`, and Mach services such as the keychain are reachable. The
environment holds no credentials, but files the user can read are
readable.

Rejected:

- **Agents running commands in Claude Code's own Bash sandbox.** It is
  realistic, since real agents run tests, and it is documented: Seatbelt
  or bubblewrap with an empty network allowlist. But it was not
  live-checked, Kiro has nothing like it, and wrapping a whole harness in
  `sandbox-exec` can't deny commands the network without denying the
  model API.
- **A container per replicate.** It has the same network problem, adds a
  Docker dependency, and needs the user's login inside.

**Consequence.** Text about running commands ("run `make test`") cannot
show an effect, so a drop verdict says nothing about it. The scorecard
states that every time.

### 4. Copies

1. **Export each distinct base revision once.** Tasks may name
   different base revisions (§6). For each distinct one, Sift makes a
   new **writable** export, reusing the snapshot export's blob
   listing: committed blobs only, symlinks and submodules skipped, no
   `.git`, so history can't leak removed text. File modes, including the
   executable bit, are kept. `source.Export` itself can't be used: it
   writes files `0o444`, drops modes, and exports only the inspected
   commit. The SIFT-29 inventory runs on each export.
2. **Derive each condition per base** by removing whole files (§5),
   using that base's inventory. A task's replicates use only the
   conditions derived from its own base revision, so a task never runs
   against another task's source tree.
3. **Strip harness configuration from every condition alike:**
   `.mcp.json`, `.claude/settings.json`, `.claude/settings.local.json`
   and `.kiro/settings/`. This is **required**, not defense in depth:
   `--setting-sources project` would otherwise apply the copy's
   permissions, `additionalDirectories` and `env`. These files are not
   instruction text, and they are removed from every condition, so the
   conditions still differ only in the text under test. The removal is
   recorded.
4. **Make each replicate's copy fresh**, in an opaque directory
   `<private temp>/sift-ablate-<random>/<random>/`. It is **not** under
   the runs directory: the default `~/.sift/runs` sits under `$HOME`, and
   an ancestor CLAUDE.md loads (Findings).
5. **Refuse bad locations before any agent runs:**
   - an ancestor of the copy holds `CLAUDE.md`, `CLAUDE.local.md`,
     `AGENTS.md`, `.claude/` or `.kiro/`;
   - the path matches Claude Code's non-loading layouts (session
     scratchpad, `.artifact-work`).

   The Kiro adapter's ancestor check (ADR 0005) is the model.
6. **Name nothing.** Neither the path nor any file in the copy names the
   condition, replicate, run or original repository.

The harness's own state in `$HOME` is left in place (Findings). Sift
removes only the empty `projects/<opaque path>` directory it caused, and
records that it did.

Rejected:

- **Git worktrees.** They carry `.git` and history.
- **Copies under the runs directory.** They are exposed to ancestor
  CLAUDE.md files.
- **One copy reused across replicates after a reset.** State could
  survive the reset.

### 5. Conditions

Conditions are defined by the SIFT-29 inventory's file kinds:

- **A, full:** the base revision as is.
- **B, domain:** root and nested instructions plus domain docs. Skills
  and rules (including commands and agent definitions) are removed.
- **C, minimal:** root instructions only.

C may have no root instructions; that is allowed and recorded. The spec
may override any condition with file globs (SIFT-35).

**B uses file kinds, not the SIFT-30 classification.** A
classification-based B (removing `restates_code` line ranges) is
rejected for the first version, for three reasons:

- it edits files rather than removing them;
- it makes a condition depend on an agent's output;
- it tests the classifier and the text at once.

A user can still express such a condition as globs. As a result, SIFT-36
needs the inventory (SIFT-29) but not the classification (SIFT-30).

**What a harness auto-loads depends on which files exist.** Under Claude
Code:

- CLAUDE.md files auto-load, including ancestors, which §4 excludes.
- AGENTS.md auto-loads only when no CLAUDE.md is present (verified for
  the root directory only).
- Skills load on invocation.

So removing a CLAUDE.md can switch an AGENTS.md on. Each condition's
manifest records, per harness, the files expected to auto-load, using
these verified rules. The SIFT-29 inventory's single auto-load flag is
a harness-agnostic approximation and is not used for this. `@`-imports
in CLAUDE.md are unverified, and the manifest flags them as "may
auto-load".

**Dangling references are left as they are.** Text that names a removed
file is never rewritten. Each condition's manifest lists its dangling
references, found by a mechanical scan of the remaining instruction
files for removed paths, and the scorecard shows them.

Rejected:

- **Rewriting references, or stub files.** Either one would make the
  conditions differ in more than the text under test.

### 6. Tasks

Tasks are user-authored in the spec only. Each has a prompt, a base
revision, a rubric, probe commands, probe-owned and hidden probe files,
and limits.

Proposing tasks from git history is **deferred, not rejected**. The idea
is a reverted commit as the task, with its tests as hidden probes. It
needs:

- a heuristic for which commits are representative;
- an approval step;
- care that the solution can't reach the agent. The copy has no `.git`,
  but public history may be in the model's training data.

It is a separate story once the core loop has produced results.

### 7. Judging and blinding

**Separate harness and model, and both must be explicit.**

- The task model, the judge harness and the judge model are required
  fields of the frozen, hashed spec (SIFT-35), because they decide the
  results. No config setting overrides them.
- **Model names are compared normalized:** lowercased, `.` turned into
  `-`, and a leading `claude-` stripped. Claude Code reports
  `claude-haiku-5-5` where Kiro spells the same model `claude-haiku-5.5`
  (ADR 0005).
- `--plan` refuses a judge whose normalized name equals the task
  model's, and refuses Kiro's `auto` for either.
- **Aliases.** An alias such as `haiku` is resolved by the canary, whose
  init event reports the task model's full ID. That ID is compared again
  before the first judge call.
- At runtime, each judge call's primary model is compared, normalized,
  with every replicate's. The primary model is the init event's `model`,
  the one the canary resolves; other `modelUsage` keys, such as an
  auxiliary small model, are recorded but not compared. A match
  invalidates the grades. On Kiro, the
  reported model is only the requested one, so there the spec check is
  the guard.
- **The current adapter can't supply the judge's primary model.** The
  Claude Code adapter requests result-only `--output-format json`,
  which has no init event, and sets `Meta.Model` to every `modelUsage`
  key joined with commas (`internal/harness/claudecode/claudecode.go`).
  Comparing that string would miss a self-judging run whenever an
  auxiliary model is listed. So SIFT-39 adds a separate
  `Meta.PrimaryModel` field, which the Claude Code adapter fills from
  the init event, for example by reading `stream-json` for judge calls.
  That mechanism, together with structured output, is checked live in
  SIFT-39. `Meta.Model` stays as it is for audits. If any Claude Code
  judge call returns an empty `PrimaryModel`, the grading step aborts
  and no grades are written.
- The judge runs through the existing read-only `harness.Run`, with
  structured output and strict decoding, plus the metadata extension
  above. Its isolation is verified for the current `json` path
  (ADR 0002, ADR 0005); a `stream-json` judge path must pass the audit
  conformance suite too (SIFT-39).

**What the judge sees.** A blinded bundle with:

- the diff;
- the built artifacts the spec names;
- the probe results, with scrubbed output;
- the frozen rubric.

It never sees transcripts or the agent's final message, which reveal
which instruction files were loaded.

**What is scrubbed:** copy paths, run and replicate IDs, condition
labels, SHAs, the original repository's path and branch, and the agent's
notes. Diff hunks that touch inventoried instruction files are left out
of the bundle and recorded, because they would reveal the condition. A
scan for every stripped identifier must find none (SIFT-39).

**Scoring.** Rubric criteria bound to a probe get their points
mechanically from Sift. The judge scores the rest, citing the diff.

**Sealing.**

- Each bundle gets a random label.
- The label-to-replicate map is written, and its SHA-256 recorded in
  the manifest before the first judge call.
- Grading code never reads the map.
- All grades are written, and their SHA-256 recorded, before the
  scorecard step opens the map.

This keeps the judge blind and the order auditable. It is procedural,
not cryptographic. That is acceptable because the prune rule is frozen
before any agent runs (SIFT-35).

Rejected:

- **A judge that sees transcripts.** The transcripts reveal the
  condition.
- **Human grading.** It is not repeatable and doesn't scale to 18 or
  more replicates, though a person can always read the bundles.
- **A cryptographic seal (commit-reveal).** It protects against a party
  this design doesn't need to defend against: a person can't change
  frozen grades without breaking the recorded hashes.

### 8. Statistics and the default prune rule

**Reported per task and condition:** each replicate's score, the
median, the range (min to max), the probe pass count, and the invalid or
not-run replicates with their reasons. There are no p-values, intervals
or significance language, and the report states the sample size.

**Replicate outcomes:**

- **Scored:** the agent finished.
- **Failed:** the agent's own fault, such as timing out or hitting its
  spend limit after starting. It scores 0 unless the spec says
  otherwise, because failure is an outcome.
- **Invalid,** excluded:
  - infrastructure errors: the harness failed to start, authentication
    failed, or an API error occurred;
  - a probe that could not start for a reason outside the agent's
    edits. When a probe fails to launch (a sandbox denial at launch, or
    a missing interpreter or tool), Sift relaunches it once, in the same
    sandbox, on a fresh copy of the replicate's own condition, without
    the agent's edits, prepared as in §3 (probe-owned files restored,
    hidden files injected). If it starts there, the failure is
    attributed to the agent's edits, for example a rewritten shebang
    naming a missing interpreter, and it counts as a probe failure.
    Only if it also fails to start there is the replicate invalid. Both
    launch attempts are recorded in the manifest. A probe that starts
    and fails, for example because the agent broke the build, is a
    probe failure and scores accordingly;
  - isolation breaches (§2, SIFT-38).
- **Not run,** excluded: the budget guard refused it before it started.

`harness.ErrBudget` is therefore split. A guard refusal is "not run". A
spend stop after the process started is "failed".

**Comparisons.** The spec's `compare` is a list of pairs (L, S), where
L's file set must strictly contain S's on every task's base.
`--plan` validates this. The
default list is `[A, B]` (skills and rules) and `[B, C]` (nested
instructions and domain docs). `margin` is the spec's `min_margin`
(default 2 rubric points).

**The rule.** For each pair, take the first rule that applies:

1. **inconclusive:** any task has fewer than 2 valid replicates of L or
   of S.
2. **inconclusive:** every valid replicate of L and S on every task has
   the same score, such as all zero.
3. **inconclusive:** on some task L's median ≥ S's median + margin, and
   on another task S's median ≥ L's median + margin (mixed).
4. **keep:** on some task L's median ≥ S's median + margin.
5. **drop:** otherwise. This includes a tie with differing scores, so
   the burden of proof is on the extra text, which costs context in
   every session.

This replaces "ties are inconclusive" in SIFT-40 and the single
`compare: A vs C` in SIFT-35. Every verdict is a recommendation; nothing
is deleted.

Rejected:

- **Means.** Too sensitive to one failed replicate when n is 3.
- **Bootstrap or significance tests.** n = 3 can't support them, and
  they invite claims the report must not make.
- **Ties as inconclusive.** With few replicates most results would be
  inconclusive, and text would never have to earn its place.
- **A single A-vs-C comparison.** It can't say which text set mattered.

### 9. Cost

`internal/cost` gains `ForAblation` (model `ablation/v1`):

```text
n         = conditions × replicates                      (per task)
canary    = canary_usd                                   (fixed $0.05 cap)
low       = canary + Σ over tasks t: n × min(task_run_usd, cap(t))
                   + tasks × n × min(judge_call_usd, cap(judge))
high      = canary + Σ over tasks t: n × ceil(t)
                   + tasks × n × ceil(judge)
ceil(x)   = cap(x) if the harness enforces budgets, else the rate
```

- `cap(t)` is the task's spec budget, and `cap(judge)` the judge's
  `agents.max_budget_usd`.
- The canary runs with a fixed `--max-budget-usd 0.05`, which is its
  term.
- Unlike ADR 0007, high uses the caps where they are enforced. The
  per-execution guard reserves each execution's whole cap while it runs,
  so a ceiling of Σ min(rate, cap) would refuse the last executions even
  when actual spend is far below it. With the caps in high, and the
  guard counting `min(reported, cap)` against the ceiling, no execution
  is refused under it. True spend is recorded separately. Harnesses
  check the limit between turns (as the conformance suite notes), so
  actual spend can exceed high by up to one turn for each execution that
  hit its cap. Where caps are not
  enforced (a Kiro judge), high falls back to the rate. The guard then
  charges only reported cost, and the estimate is the only bound, as in
  ADR 0007.
- Probes cost no API spend.
- The new rates `cost.rates.task_run_usd` and `cost.rates.judge_call_usd`
  are uncalibrated guesses, and the manifest records the estimate and
  the actual spend.
- `contract.CostEstimate` gains optional ablation fields, including a
  per-role "enforces budget" flag (task, judge), so a Claude Code task
  harness with a Kiro judge is described correctly. The existing
  `HarnessEnforcesBudget` field stays for audits, so the change is
  additive (as ADR 0007 kept `cost`). The schemas are regenerated.
- A 2-task experiment (18 task runs, 18 judge calls) exceeds the
  default $15 `cost.budget_usd`, especially with caps in high, so the
  ADR 0007 gate (prompt or `--yes`) applies unchanged.
- **The high estimate is the run's ceiling**, whether the run was
  approved over budget or was within it. The per-replicate check and the
  per-execution guard use it, not `cost.budget_usd`, so an approved run
  isn't cut off partway.
- `--allow-exec` is a separate consent and doesn't touch the gate's
  approval rules.

### 10. Reuse from `internal/bench`, and what must change

Carried over as a pattern:

- **The live driver's shape:** estimate first, check the budget before
  each unit, interruptible so SIGINT keeps completed replicates.
- **Raw results with recomputed verdicts** (ADR 0008 §4): scores, probe
  results and init events, with input digests (the frozen spec's
  SHA-256, condition digests), so `sift report --regenerate` rebuilds
  the scorecard without agents.
- **The live test gated by `SIFT_ABLATE=1`.**

Code changes required (assigned to tickets):

- **Generalize the per-execution `guard`** (`internal/bench/run.go`) to
  wrap `TaskRunner` as well as `Harness`, and move it to a shared
  package. Its budget is the high estimate (§9). Because that already
  sums the caps the guard reserves, the audit-specific `reserve()` and
  `RecommendedBudget` are not needed for ablation (SIFT-37).
- **Move `internal/harness/internal/proc`** to `internal/proc`, so the
  probe runner can use it (SIFT-37).
- **Add the writable, mode-preserving export of an arbitrary revision**
  (§4, SIFT-36).
- **Write a new task-mode conformance suite.** The current one is
  audit-only (SIFT-37).
- **Expose the judge's primary model** as `Meta.PrimaryModel` from the
  Claude Code adapter (§7, SIFT-39).

Not carried over: fixtures, answer keys, matching rules and `audit.Run`.

## Guarantees

**Enforced by the harness** (Claude Code 2.1.339, verified live with
API-key auth only):

- file tools and skills only, with no shell or web tool (shell lines
  run by skills as they load are blocked by documented settings, not
  yet verified: see below);
- writes and reads confined to the copy, and no writes to `.claude/**`
  (verified without skill grants; against a skill's `allowed-tools`
  grants this rests on the documented outside-working-directory
  blocks, not yet verified: see below);
- the condition's CLAUDE.md loaded and its skills invocable;
- the user's CLAUDE.md, skills, hooks, marketplace plugins and MCP
  servers not loaded;
- the copy's hooks and MCP servers not run;
- a per-execution spend limit.

**Enforced by Sift** (by design, in SIFT-36 and SIFT-37):

- opaque copies outside the runs directory, with ancestor and path
  checks;
- no `.git`, and harness configuration stripped;
- the per-run canary (SIFT-37), and the per-replicate init-event checks
  (captured in SIFT-37, evaluated in SIFT-38);
- the probe preflight, and probes in an OS sandbox with no network and
  no credentials in the environment (macOS profile verified, except that
  Unix sockets were allowed);
- process-group cleanup;
- the audited repository's fingerprint before and after.

**Not guaranteed:**

- **No OS sandbox for the harness process,** which has the user's
  privileges and network.
- **Harness state is written to `$HOME`.**
- **Builtin plugins vary by account or home state.** They are recorded
  and must match the canary.
- **Managed settings and hooks still apply.**
- **Bundled and managed skills are exempt** from
  `disableSkillShellExecution`. The `Bash` deny rule still covers them.
- **Probes can read user-readable files and reach Mach services.**
- **Unverified:**
  - Kiro task mode;
  - the Linux sandbox;
  - the Unix-socket denial;
  - any OAuth session, claude.ai connectors included;
  - `@`-imports;
  - that skill-load shell lines (`` !`command` ``) are blocked;
  - that skill `allowed-tools` grants can't reach outside the copy or
    into `.claude/**`;
  - that the auto-memory switch prevents writes.

These limits go in every ablation manifest (`policy.unenforced`) and
scorecard.

## Consequences

- The first version runs only on Claude Code, and probes run only on
  macOS until the Linux sandbox is verified.
- Instructions about running commands and subagent definitions can't be
  measured yet. The scorecard says so.
- Claude Code's discovery rules (ancestor files, scratchpad paths,
  AGENTS.md fallback) affect validity. The per-run canary re-checks the
  essentials on every run and every harness version.
- With 3 replicates, expect many inconclusive verdicts. The kill
  criterion in §1 decides whether the command stays.
- Follow-up tickets SIFT-35 to SIFT-40 are updated to match:
  - **SIFT-35:** comparisons list, `--allow-exec`, probe environment and
    files, `base_expect`, judge settings, new rates, refusing probes off
    macOS.
  - **SIFT-36:** writable export and inventory per task base revision,
    required config stripping, auto-load rules, dangling references.
    It no longer needs SIFT-30.
  - **SIFT-37:** `TaskRunner` for Claude Code only, the canary, the
    probe lifecycle, launch-failure relaunch and preflight, the guard
    and `proc` moves, the task-mode conformance suite.
  - **SIFT-38:** Claude Code transcripts only, and evaluation of the
    replicate checks. It runs before grading.
  - **SIFT-39:** grades the recorded probe results; judge rules; the
    `Meta.PrimaryModel` adapter extension. It now
    also waits on SIFT-38, because validity comes from the access audit.
  - **SIFT-40:** the rule above, and the scorecard caveats.
