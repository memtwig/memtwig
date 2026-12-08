---
stato: attivo
valido dal: 2026-03-01
Aggiornato: 2026-12-06
tags: [memtwig, go, memoria, agenti]
---
# Memtwig

Memoria persistente in Markdown per agenti AI (Claude Code, Codex, Antigravity), scritta in Go puro senza CGO.
Indice SQLite FTS5 con `modernc.org/sqlite`, ricerca ibrida BM25 + embedding fusa con RRF.

## Sezioni
- [Ranking e ricerca](memtwig/ranking.md)
- [Memtwig Cloud](memtwig/cloud.md)
- [Hook di iniezione](memtwig/hook.md)

## Stato
- [2026-11-30 · release] Pubblicata la 1.7.0 con il curatore che decide le proposte con scadenza 7 giorni.
- [2026-12-01 · release] Pubblicata la 1.7.1 con il comando `memtwig upgrade`.
- [2026-12-06 · roadmap] Prossimo passo: harness `memtwig eval` per misurare regressioni prima di ogni release.
