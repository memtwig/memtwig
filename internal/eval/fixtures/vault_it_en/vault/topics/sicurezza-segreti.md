---
stato: attivo
Aggiornato: 2026-11-21
tags: [sicurezza, segreti, keytwig]
---
# Gestione dei segreti

Regola generale: nessun token, password o chiave API va mai scritto nelle note o nei repository.

- I segreti vivono in Keytwig ([[projects/keytwig]]) e nei file `.env` fuori dal vault.
- Rotazione delle chiavi dei clienti ogni 6 mesi o subito dopo la fine di un contratto.
- [2026-11-21 · regola] Le chiavi API dei clienti esteri si condividono solo tramite link monouso di 1Password.
