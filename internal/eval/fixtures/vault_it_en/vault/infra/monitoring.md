---
stato: attivo
valido dal: 2026-06-01
Aggiornato: 2026-11-02
tags: [monitoring, uptime-kuma, ntfy]
---
# Monitoring

Uptime Kuma su `falco` controlla tutti i siti e servizi ogni 60 secondi.

- ~~[2025-04-01 · stack] Grafana + Prometheus su server Aruba.~~ SUPERATO, vedi [[archivio/infra/grafana]].
- [2026-06-01 · stack] Uptime Kuma con notifiche push su ntfy (topic privato) e email di riserva.
- [2026-11-02 · alert] Se un sito cliente va giù ricevo la notifica sul telefono entro 2 minuti.
