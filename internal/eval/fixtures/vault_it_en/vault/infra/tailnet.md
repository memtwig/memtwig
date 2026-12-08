---
stato: attivo
Aggiornato: 2026-11-05
tags: [tailscale, rete, vpn]
---
# Tailnet

Rete privata Tailscale che collega tutte le mie macchine. MagicDNS attivo sul dominio `falco.ts.net`.

| Host | Ruolo | IP tailnet |
|---|---|---|
| falco | server Hetzner | 100.64.10.1 |
| gufo | NAS di casa | 100.64.10.2 |
| passero | laptop di lavoro | 100.64.10.3 |
| vps-ovh-1 | VPS siti clienti | 100.64.10.4 |

- [2026-11-05 · acl] ACL: i dispositivi dei clienti vedono solo il loro servizio, mai SSH.
- L'accesso SSH a tutti i server avviene solo dall'host `passero`.
