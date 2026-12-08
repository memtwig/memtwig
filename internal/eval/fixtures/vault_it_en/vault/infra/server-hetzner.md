---
stato: attivo
valido dal: 2026-07-15
Aggiornato: 2026-11-18
tags: [server, hetzner, docker]
---
# Server Hetzner `falco`

Server dedicato Hetzner AX52 (Ryzen 7 7700, 64 GB RAM, 2x1 TB NVMe in RAID1) a Falkenstein. Sostituisce il vecchio server Aruba dal 2026-07-15.

- Sistema: Ubuntu 24.04 LTS, Docker 27, Coolify per i deploy.
- IP pubblico solo per 80/443 dietro Cloudflare; SSH raggiungibile esclusivamente via tailnet.
- Servizi: Memtwig Cloud, Twenty CRM, Fatturino, Postgres 17, Uptime Kuma.

## Firewall

```bash
## regole base: niente SSH pubblico
ufw default deny incoming
ufw allow 80,443/tcp
## SSH solo dall'interfaccia tailscale
ufw allow in on tailscale0 to any port 22
```

- [2026-11-18 · hardening] Attivato fail2ban anche su Coolify e aggiornamenti automatici di sicurezza.
