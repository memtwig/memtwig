---
stato: attivo
valido dal: 2026-08-30
Aggiornato: 2026-11-28
tags: [crm, twenty, self-hosted]
---
# CRM Twenty

Twenty CRM self-hosted in Docker su `falco`, sostituisce il [vecchio CRM Laravel](vecchio-crm.md).

- [2026-08-30 · migrazione] Migrati 1.240 lead e 310 preventivi dal vecchio CRM.
- [2026-10-05 · config] Raggiungibile solo via tailnet su `crm.falco.ts.net`, nessuna esposizione pubblica.
- [2026-11-28 · integrazione] Webhook verso Fatturino per creare la bozza di fattura quando un preventivo viene accettato.
