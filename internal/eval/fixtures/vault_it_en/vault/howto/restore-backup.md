---
stato: attivo
Aggiornato: 2026-11-03
tags: [howto, backup, restic]
---
# Come ripristinare un backup restic

1. Esportare le credenziali R2 da Keytwig con `keytwig_run`.
2. Elencare gli snapshot: `restic snapshots --host falco`.
3. Ripristinare in una cartella temporanea, mai direttamente sopra i dati vivi.

## Note
- Il test di restore mensile richiede circa 20 minuti per 50 GB.
