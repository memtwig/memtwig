---
stato: attivo
Aggiornato: 2026-12-04
tags: [memtwig, cloud, saas]
---
# Memtwig Cloud

Part of: [[projects/memtwig]]

Versione SaaS multi-tenant: una cartella per utente su NVMe con `index.db` SQLite in WAL e repo git locale.
Control plane su Postgres condiviso (utenti, tenant, sessioni, coda job senza Redis).

- [2026-11-18 · infra] Gira sul server dedicato `falco` (Hetzner AX52), vedi [server Hetzner](../../infra/server-hetzner.md).
- [2026-12-02 · billing] Fatturazione tramite Polar come Merchant of Record, niente Stripe diretto per l'UE.
- [2026-12-04 · import] Import a freddo da export ChatGPT, Claude e Obsidian ZIP nella cartella `imported/`.
