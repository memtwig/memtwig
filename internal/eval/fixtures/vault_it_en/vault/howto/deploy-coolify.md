---
stato: attivo
Aggiornato: 2026-10-25
tags: [howto, deploy, coolify]
---
# Come fare il deploy con Coolify

Procedura per pubblicare una nuova app sull'host `falco` con Coolify.

1. Creare il progetto in Coolify e collegare il repo GitHub privato.
2. Impostare le variabili d'ambiente dal pannello, mai nel repo.
3. Abilitare il healthcheck su `/healthz` e il deploy automatico sul branch `main`.
4. Verificare i log sull'host dopo il primo deploy.

```bash
## controllare lo stato dei container sull'host
docker ps --format '{{.Names}} {{.Status}}'
```
