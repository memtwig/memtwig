---
stato: attivo
Aggiornato: 2026-11-15
tags: [backup, restic, r2]
---
# Backup

Backup notturni con restic verso Cloudflare R2, bucket `backup-restic`.

- Orario: ogni notte alle 03:00 da `falco`, alle 03:30 da `vps-ovh-1`.
- Retention: 7 giornalieri, 4 settimanali, 12 mensili.
- Test di restore mensile il primo lunedì del mese.
- [2026-11-15 · cliente] Da gennaio 2027 i backup di Ferramenta Rossi diventano giornalieri anche per il gestionale.
