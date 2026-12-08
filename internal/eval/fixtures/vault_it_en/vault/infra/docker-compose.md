---
stato: attivo
Aggiornato: 2026-09-22
tags: [docker, compose, convenzioni]
---
# Convenzioni Docker Compose

Regole per tutti gli stack compose su `falco` e `vps-ovh-1`.

```yaml
## ogni servizio ha healthcheck e restart policy
services:
  app:
    image: ghcr.io/vittorio/app:1.4.2
    restart: unless-stopped
## i volumi vanno sempre in /srv/<progetto>/data
    volumes:
      - /srv/app/data:/data
```

- Immagini sempre con tag di versione, mai `latest`.
- [2026-09-22 · regola] Log limitati con `max-size: 10m` e `max-file: 3` per non riempire il disco.
