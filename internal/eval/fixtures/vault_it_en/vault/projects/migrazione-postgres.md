---
stato: chiuso
valido dal: 2026-09-01
Aggiornato: 2026-10-20
tags: [postgres, mysql, migrazione, ferramenta-rossi]
---
# Migrazione MySQL → Postgres per Ferramenta Rossi

Migrazione del database del gestionale di [Ferramenta Rossi](../clients/ferramenta-rossi.md) da MySQL 5.7 a Postgres 17.

- [2026-09-01 · piano] Usare pgloader con finestra di fermo di 2 ore la domenica mattina.
- [2026-10-19 · esecuzione] Database migrato in 1h40, 3,2 GB, nessuna perdita di dati.
- [2026-10-20 · chiusura] Progetto chiuso; il database gira ora sull'istanza Postgres di `falco` (vedi [[infra/postgres]]).
