---
stato: parcheggiato
Aggiornato: 2026-04-11
tags: [howto, tls, certbot]
---
# Rinnovo manuale certificati TLS

Procedura vecchia con certbot per i siti senza Caddy. Ormai quasi inutile: Caddy e Cloudflare rinnovano da soli.

- `certbot renew --dry-run` per verificare.
- Ricordarsi di ricaricare nginx dopo il rinnovo.
