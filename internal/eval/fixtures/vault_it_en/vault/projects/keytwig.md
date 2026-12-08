---
status: active
updated: 2026-11-21
tags: [secrets, go, cli]
---
# Keytwig

Local secrets manager for AI agents: the agent never sees secret values, it calls `keytwig_http` or `keytwig_run` with placeholders.

- [2026-10-02 · design] Secrets are stored encrypted with age, master key in the OS keyring.
- [2026-11-21 · feature] Per-secret `allowed_hosts` so a token can only be sent to the hosts listed in config.toml.
