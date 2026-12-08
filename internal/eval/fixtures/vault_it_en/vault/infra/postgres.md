---
stato: attivo
Aggiornato: 2026-11-26
tags: [postgres, database]
---
# Postgres su `falco`

Istanza Postgres 17 in Docker condivisa da Fatturino, Twenty CRM e il gestionale di Ferramenta Rossi.

- ~~[2026-10-20 · porta] In ascolto sulla porta 5432.~~ SUPERATO 2026-11-26.
- [2026-11-26 · porta] Spostata sulla porta 5433 per evitare conflitti con il Postgres del control plane di Memtwig Cloud.
- Backup logico con `pg_dump` ogni notte alle 02:30, prima di restic.
- Accesso solo dalla tailnet, utente separato per ogni applicazione.
