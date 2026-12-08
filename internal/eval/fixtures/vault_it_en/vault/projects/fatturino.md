stato: attivo
valido dal: 2026-05-10
Aggiornato: 2026-12-01
proprietario: vittorio

# Fatturino

Piccola web app per la fatturazione elettronica dei miei clienti freelance: genera XML FatturaPA e lo invia allo SDI tramite intermediario.
Stack: Go + htmx + SQLite, deploy con Coolify su `falco`.

- [2026-05-10 · avvio] Obiettivo: fatturare in 2 minuti senza usare il portale dell'Agenzia delle Entrate.
- [2026-09-03 · sdi] Intermediario scelto: Aruba Fatturazione Elettronica tramite API REST, costo 25 euro/anno.
- [2026-11-14 · feature] Aggiunta la numerazione automatica per anno e il codice destinatario `M5UXCR1` di default.
- [2026-12-01 · bug] Il bollo virtuale da 2 euro va aggiunto sopra i 77,47 euro per le fatture in regime forfettario.

Vedi anche [[topics/fatturazione-elettronica]].
