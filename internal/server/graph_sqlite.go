package server

import (
	"context"
	"path"
	"strings"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/graph"
	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/scope"
)

// graphFromSQLite builds the Studio graph from the derived index (documents +
// graph_nodes + graph_edges) instead of walking and re-parsing every note on disk.
// RBAC is enforced exactly like the legacy path: only the principal's active vaults
// (p.Vaults) and paths they allow (p.PathGlobs) become nodes, and an edge is emitted
// only when both endpoints are visible. ok=false (no store, or no graph rows for the
// active vaults yet) tells the caller to fall back to the WalkNotes scanner.
func (s *Server) graphFromSQLite(ctx context.Context, active []scope.ActiveVault) ([]graphNode, []graphEdge, bool) {
	if s.Store == nil || s.Store.DB == nil || len(active) == 0 {
		return nil, nil, false
	}
	db := s.Store.DB
	ph := make([]string, len(active))
	args := make([]any, len(active))
	for i, av := range active {
		ph[i] = "?"
		args[i] = av.Name
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM graph_nodes WHERE vault_id IN (`+strings.Join(ph, ",")+`)`, args...).Scan(&n); err != nil || n == 0 {
		return nil, nil, false
	}

	var nodes []graphNode
	var edges []graphEdge
	edgeSeen := map[string]bool{}
	addEdge := func(src, dst, kind string) {
		if src == dst || src == "" || dst == "" {
			return
		}
		k := src + "->" + dst
		if kind == "contains" {
			k += ":contains"
		}
		if edgeSeen[k] {
			return
		}
		edgeSeen[k] = true
		edges = append(edges, graphEdge{Source: src, Target: dst, Kind: kind})
	}

	for _, av := range active {
		root := config.ExpandHome(av.Config.Path)
		props, _ := proposal.List(root, false)
		propByPath := map[string]int{}
		for _, pr := range props {
			propByPath[pr.Path]++
		}
		vaultNodeID := "vault:" + av.Name
		nodes = append(nodes, graphNode{
			ID: vaultNodeID, Kind: "vault", Vault: av.Name, VaultKind: av.Config.Kind,
			Label: av.Name, DefaultWrite: av.Config.DefaultWrite, OpenProposals: len(props),
		})

		// Live (non-archive) documents, same visibility rules as vault.WalkNotes.
		rows, err := db.QueryContext(ctx, `SELECT rel_path, title, status, owner, size_bytes
			FROM documents WHERE vault_id = ? AND is_archived = 0 ORDER BY rel_path`, av.Name)
		if err != nil {
			return nil, nil, false
		}
		byPath := map[string]string{}
		byBase := map[string]string{}
		byTitle := map[string]string{}
		for rows.Next() {
			var rel, title, status, owner string
			var size int64
			if rows.Scan(&rel, &title, &status, &owner, &size) != nil {
				continue
			}
			if rel == "index.md" || rel == "README.md" || hiddenGraphDir(rel) || !av.AllowsPath(rel) {
				continue
			}
			nid := "note:" + av.Name + ":" + rel
			byPath[rel] = nid
			base := strings.ToLower(strings.TrimSuffix(path.Base(rel), ".md"))
			if _, dup := byBase[base]; !dup {
				byBase[base] = nid
			}
			if t := strings.ToLower(strings.TrimSpace(title)); t != "" {
				if _, dup := byTitle[t]; !dup {
					byTitle[t] = nid
				}
			}
			folder := "root"
			if i := strings.Index(rel, "/"); i != -1 {
				folder = rel[:i]
			}
			label := title
			if label == "" {
				label = rel
			}
			nodes = append(nodes, graphNode{
				ID: nid, Kind: "note", Vault: av.Name, VaultKind: av.Config.Kind, Label: label,
				Path: rel, Folder: folder, Status: status, Owner: owner, SizeBytes: size,
				OpenProposals: propByPath[rel],
			})
			addEdge(vaultNodeID, nid, "contains")
		}
		rows.Close()

		resolve := func(key string) string {
			switch {
			case strings.HasPrefix(key, "doc:"):
				return byPath[strings.TrimPrefix(key, "doc:")]
			case strings.HasPrefix(key, "wiki:"):
				name := strings.TrimPrefix(key, "wiki:")
				if id := byBase[name]; id != "" {
					return id
				}
				return byTitle[name]
			}
			return ""
		}
		erows, err := db.QueryContext(ctx, `SELECT sn.node_key, dn.node_key, e.kind
			FROM graph_edges e
			JOIN graph_nodes sn ON sn.id = e.src_id
			JOIN graph_nodes dn ON dn.id = e.dst_id
			WHERE e.vault_id = ? AND e.kind <> ?
			ORDER BY sn.node_key, dn.node_key, e.kind`, av.Name, graph.KindHasTag)
		if err != nil {
			return nil, nil, false
		}
		for erows.Next() {
			var src, dst, kind string
			if erows.Scan(&src, &dst, &kind) != nil {
				continue
			}
			sid, did := resolve(src), resolve(dst)
			if sid == "" || did == "" {
				continue // an endpoint is outside the principal's scope (or unresolved)
			}
			studioKind := "link"
			if kind == graph.KindDecides {
				studioKind = "decision"
			}
			addEdge(sid, did, studioKind)
		}
		erows.Close()
	}
	return nodes, edges, true
}

// hiddenGraphDir mirrors the directories vault.WalkNotes never descends
// into, plus every dot-prefixed segment (so .episodes/*.jsonl never shows
// up as a clickable graph node).
func hiddenGraphDir(rel string) bool {
	if strings.HasPrefix(path.Base(rel), ".") {
		return true
	}
	for _, seg := range strings.Split(path.Dir(rel), "/") {
		if seg == "." {
			continue // path.Dir of a root-level file: not a hidden segment
		}
		if strings.HasPrefix(seg, ".") {
			return true
		}
		switch seg {
		case ".git", ".curator", "private", "archive", "archivio", "bin", "node_modules":
			return true
		}
	}
	return false
}
