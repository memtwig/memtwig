---
stato: attivo
Aggiornato: 2026-12-05
tags: [memtwig, regole, agenti]
---
# Regole della memoria degli agenti

Come gli agenti devono scrivere nel vault.

- I fatti dei progetti vanno in `projects/`, `clients/`, `infra/`; le preferenze personali solo in `persona/`.
- Ogni bullet datato inizia con `[YYYY-MM-DD · fonte]`.
- Le note vive restano sotto 8 KB: lo storico superato si sposta in `archive/` in sola aggiunta.
- Le decisioni confermate si registrano con `memory_decide` nel file `decisions/YYYY-MM.md` del mese.
- Mai salvare segreti, token o trascrizioni grezze delle chat.
