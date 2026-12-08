---
status: active
updated: 2026-12-06
tags: [ai, agents, memory, research]
---
# AI agent memory: research notes

Notes on how long-term memory for coding agents is evaluated.

- LongMemEval (ICLR 2025): 500 questions testing information extraction, multi-session reasoning, temporal reasoning, knowledge updates and abstention.
- LoCoMo: long multi-session dialogues, around 300 turns per conversation.
- Lesson from public audits: never tune on the held-out set and always report retrieval recall separately from LLM-judge accuracy.
