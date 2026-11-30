# Governance, Proposals & Hygiene

`memtwig` separates **direct personal memory** from **reviewed team/client memory** so agents can capture facts without silently overwriting human-owned notes or leaking secrets.

## Write Modes (`default_write`)

Each vault in `config.toml` sets `default_write`:

| Mode | Default for | `memory_write` / `memory_delete` | `memory_propose` / `memory_decide` |
| --- | --- | --- | --- |
| `direct` | `kind = "personal"` | Allowed (unless owner-locked or protected) | Allowed |
| `propose` | `kind = "org"` | Rejected (must use `memory_propose`) | Queued in `.curator/proposals.json` |
| `readonly` | — | Rejected | Rejected |

## Owner-Locked Notes

Any note with an `owner` field in YAML frontmatter or an `Owner:` / `Proprietario:` header in its first 12 lines is **owner-locked**:

```markdown
---
status: active
owner: vittorio
valid_from: 2026-11-23
updated: 2026-11-23
---
```

When an agent calls `memory_write` on an owner-locked note (even in a `direct` vault), `memtwig` rejects the write and instructs the agent to use `memory_propose`. Similarly, `memtwig decide --note <path>` queues a proposal instead of appending directly. Owner-locked notes over the size cap get a `split` proposal from `memtwig split`.

## Proposals & Deterministic IDs

Proposals are stored in `<vault>/.curator/proposals.json` with a deterministic 12-character hex SHA-1 ID computed from:

```text
sha1(kind + "|" + normalized_rel_path + "|" + lowercased_whitespace_collapsed_content)[:12]
```

Closed proposals (approved, rejected and expired) are appended to `<vault>/.curator/history.jsonl`. If an agent proposes the exact same change again after it was approved or rejected, `proposal.Add` sees the ID in `history.jsonl` and refuses to reopen it. Expired proposals, and proposals rejected as stale, may be proposed again.

## Proposals Never Wait for a Human (v1.7.0)

Proposals are decided by the nightly curator (an agent routine, or `curate --llm`), not by a person. Four rules keep the queue empty:

- **One open proposal per note.** `memory_propose` and `memtwig proposal add` on a note that already has an open proposal do not queue a new one: they answer with the open IDs. Decide those first, or pass `supersedes` (MCP) with their IDs to replace them; the replaced ones are closed as `rejected` with `superseded by <id>`.
- **Stale check on approve.** Every proposal records `base_hash`, the SHA-256 of the note when it was proposed. Approving an `update`, `create`, `delete` or `split` on a note that changed since then fails with `stale`: reject it with a reason starting with `stale` and propose again on the current note. Appends are never stale. Proposals made before v1.7.0 have no hash: they count as stale for `update`, `delete` and `split`, and for `create` when the file now exists.
- **Expiry.** `memtwig curate` closes open proposals older than `proposal_max_age_days` (vault setting, default `7`, `-1` disables) with status `expired` and writes them to `history.jsonl`. So nothing stays open even when no agent runs.
- **LLM curator.** `memtwig curate --llm` with an `[llm]` provider also decides every open proposal: stale ones are rejected without a call, the others are approved or rejected by the model, which sees the current note and the diff. Answers that cannot be parsed leave the proposal open and are reported.

Agents decide through MCP: `memory_proposals` lists the open proposals with a readable diff and a `STALE` flag, `memory_proposal_decide {id, action: approve|reject, reason}` applies or closes one (reason required to reject, recorded as `decision_reason`).

Manage proposals from the CLI:

```bash
# List open proposals (add --all to include closed ones; --json gives every active vault, with diff and stale flag)
memtwig proposal list
memtwig proposal list --json

# Approve or reject with a recorded reason (what the curator uses)
memtwig proposal decide <id> approve --reason "still true against the current note"
memtwig proposal decide <id> reject --reason "stale: note changed, re-proposed as <new id>"

# Shortcuts: approve and apply, or reject (recorded in history.jsonl so it will not reopen)
memtwig proposal ok <id>
memtwig proposal no <id> "duplicate of infra/redis.md"

# Close proposals older than proposal_max_age_days (or --days N) as expired
memtwig proposal expire
```

## Keeping Notes Under the Cap (`memtwig split`)

Every live note stays under `max_note_bytes` (default `8192`). `memtwig split <note.md>` or `memtwig split --all-oversize` (add `--dry-run` to see the plan, `--json` for agents) works in two steps and never removes text:

1. Superseded lines (`~~strikethrough~~`, `SUPERATO`/`SUPERSEDED`, `superato da ...`, `superseded by ...`, `[superato]`) move verbatim to `<dir>/archive/<file>.md` (or the `archivio/` folder the vault already uses), append-only, with a dated pointer left in the note.
2. If the note is still too big, it is split by H2 section (then H3, then paragraph blocks) into sub-notes `<dir>/<name>/<section>.md`. The original path becomes a short hub with the title, metadata, preamble and links to every sub-note, so links pointing at it keep working. Sub-notes repeat the metadata, carry a `description:`/`descrizione:` line and link back to the hub; relative links in moved text are rewritten. A memtwig-managed `index.md` is regenerated.

Exempt: `decisions/`, `decisioni/`, `archive/`, `archivio/`, `private/`, `index.md`, `README.md`, plus the vault's `oversize_exempt` globs (for example `oversize_exempt = ["progetti/talia/**"]`), which `check` and `curate` honor too. Owner-locked notes, and every note in a `propose` vault, get a `split` proposal instead; approving it runs the same split if the note has not changed.

## Linting & Secret Scanning (`memtwig check`)

`memtwig check [--json]` runs deterministic checks across all active vaults and exits non-zero if any `error` is found:

- **Blocking errors**:
  - `secret_detected`: OpenAI (`sk-...`), Anthropic (`sk-ant-...`), GitHub (`ghp_...`, `github_pat_...`), AWS (`AKIA...`), Slack (`xox...`), and PEM private key headers (`-----BEGIN ... PRIVATE KEY-----`)
  - `invalid_utf8`: non-UTF-8 Markdown files
  - `future_date`: `updated` / `Aggiornato` date later than today
  - `broken_link`: relative `.md` links in `index.md` that do not exist on disk
- **Warnings**:
  - `oversize_note`: file exceeds `max_note_bytes` (default `8192`); fix with `memtwig split`
  - `missing_updated`: missing `updated` / `Aggiornato` header (outside `decisions/` and `decisioni/`)
  - `duplicate_link`: duplicate `.md` links in `index.md`

## Decisions, Invalidation & Curation

- **`memtwig decide <summary> [--project <name>] [--note <rel-path>]`**: prepends a dated bullet to `decisions/YYYY-MM.md` (newest at top) and either appends to `--note` (if `direct` and not owner-locked) or creates a proposal.
- **`memtwig invalidate <rel-path> --match <substring> [--reason <text>]`**: moves matching lines out of a live note into `<dir>/archive/<file>` (append-only) and leaves a dated pointer in the live note.
- **`memtwig delete <rel-path> [--propose] [--reason <text>] [--force]`**: removes a live Markdown note from disk and the local SQLite index (respecting owner-locks, `propose` mode, and protected paths/archives/decision logs).
- **`memtwig curate [--stale-days 90]`**: expires proposals older than `proposal_max_age_days`, lists oversize notes (`oversize_paths`, fixed by `memtwig split`), creates proposals for stale active notes and for decisions missing from their note, and regenerates `index.md`. When `[llm]` is configured (`openai`, `openrouter` or `ollama`), `--llm` also compares related note pairs, creating `review` proposals for contradictions or overlaps, and decides every open proposal. `--print-routine` prints the nightly agent routine, which ends with zero open proposals and no oversize note.
- **`memtwig sync [--push] [-m <msg>]`**: runs `check`, commits dirty vault changes, optionally runs `git pull --rebase && git push`, and refreshes the SQLite index.

## Team RBAC & Audit Log

For shared HTTP deployments, `[server]` supports token-scoped RBAC and an append-only JSONL audit log:

- **Roles**: `reader`, `proposer`, `writer`, `admin`
- **Scoping**: each `[[server.tokens]]` entry restricts `vaults` and `path_globs`
- **Audit trail**: every event records `timestamp`, `actor`, `role`, `harness`, `action`, `vault`, `path`, `outcome` (`ok | denied | error`), and `detail` in `audit_log_path`
