---
stato: attivo
Aggiornato: 2026-12-03
tags: [memtwig, hook]
---
# Memtwig: hook di iniezione

Part of: [[projects/memtwig]]

L'hook `UserPromptSubmit` cerca note rilevanti e le inietta nel contesto dell'agente prima di ogni turno.

- [2026-11-10 · design] Le frasi di cortesia ("grazie", "ok procedi") non devono iniettare nulla: gate con regex.
- [2026-11-25 · bug] Dedup per conversazione basato su hash del prompt in `~/.cache/memtwig/hook-seen.json`.
- [2026-12-03 · token] Budget target: meno di 800 token iniettati per turno.
