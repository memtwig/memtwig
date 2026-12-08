package mcp

import (
	"context"

	"github.com/memtwig/memtwig/internal/curator"
)

// Live usage telemetry: every MCP read/write path feeds memory_telemetry through
// curator.RecordUsage, which is best-effort and bounded (curator.LiveBusyTimeout), so a
// read-only, locked or missing index never fails or stalls a tool call.

func (s *Server) recordUsage(ctx context.Context, events []curator.UsageEvent) {
	if s == nil || s.Store == nil || s.Store.DB == nil || len(events) == 0 {
		return
	}
	curator.RecordUsage(ctx, s.Store.DB, events, nowFunc())
}

// recordNoteUsage records one note-level event of kind for each rel path in vaultName.
func (s *Server) recordNoteUsage(ctx context.Context, vaultName string, kind curator.UsageKind, rels ...string) {
	if vaultName == "" || len(rels) == 0 {
		return
	}
	events := make([]curator.UsageEvent, 0, len(rels))
	for _, rel := range rels {
		if rel != "" {
			events = append(events, curator.UsageEvent{Vault: vaultName, RelPath: rel, Kind: kind})
		}
	}
	s.recordUsage(ctx, events)
}
