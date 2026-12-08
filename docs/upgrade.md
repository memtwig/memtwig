# Upgrade notes

Actions to take after installing a new memtwig version. `memtwig upgrade` reads this file from
the binary, checks each action against the live vaults and says whether it is still needed.
`memtwig upgrade --json` is the machine-readable form; `memtwig upgrade --check` exits 1 while an
actionable item is left (updating the routine copy is advisory and does not count). The nightly
routine revision is printed at the top of the prompt returned by `memtwig curate --print-routine`.

## 1.7.0

### update-routine: Update the nightly routine to revision v3
The nightly curator decides every open proposal and splits every oversize note on each run. v3
orients on the deterministic Sleep Packet (`memtwig curate --brief --json`), exits in one turn
when the vault is clean, resolves contradictions with invalidate proposals, anchors relative
dates and refreshes profile and hub dossiers with prediction-error deltas only.
Copy the current prompt into each scheduled agent routine (Claude Code, Codex, OpenBot, T3 Code).
Routine revision: v3
Command: `memtwig curate --print-routine`
Check: routine

### decide-proposals: Decide open proposals
Proposals never wait for a human now. The curator approves what is still true against the current
note and rejects the rest with a reason. Until the routine runs, decide them yourself.
Command: `memtwig proposal list --json`
Check: proposals

### split-oversize: Split notes over max_note_bytes
Every live note above the cap must be split behind a hub, not only the largest ones at night.
Command: `memtwig split --all-oversize`
Check: oversize

### refresh-index: Refresh the search index
After a version change, rebuild the local SQLite index so search sees the current chunking.
Command: `memtwig index`
Check: index
