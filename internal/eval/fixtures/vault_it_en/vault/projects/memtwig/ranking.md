---
stato: attivo
Aggiornato: 2026-12-05
tags: [memtwig, ranking, bm25]
---
# Memtwig: ranking e ricerca

Part of: [[projects/memtwig]]

- [2026-10-12 · design] Fusione RRF con k=60 tra ramo BM25 (FTS5, prefissi `term*`) e ramo vettoriale coseno.
- [2026-11-02 · bug] Le elisioni italiane come `dell'api` e `nell'indice` non vengono spezzate dal tokenizer: la query "api" non trova "dell'api".
- [2026-11-20 · idea] Aggiungere boost per stato (`attivo > parcheggiato > chiuso`) e per la data dei bullet.
- [2026-12-05 · misura] Soglia coseno di default 0.45, top-k di default 5, snippet massimo 400 caratteri.
