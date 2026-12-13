package cloud

import (
	"errors"
	"net/http"

	"github.com/memtwig/memtwig/internal/proposal"
)

// Never use a path from the proposal store for a preview or decision until
// it has passed the same checks as a panel edit.
func visibleProposal(root string, p proposal.Proposal) bool {
	rel, _, err := validateCloudNotePath(root, p.Path)
	return err == nil && rel == p.Path && !isPrivatePath(rel)
}

func (s *CloudServer) handleProposals(w http.ResponseWriter, r *http.Request) {
	t, readOnly, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, 401, "unauthorized")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	var result any
	err = s.tenants.WithTenantRead(r.Context(), t.ID, TenantOptions{ReadOnly: readOnly}, func(tc *TenantContext) error {
		root := tc.VaultDir
		if id != "" {
			p, ok, err := proposal.Get(root, id)
			if err != nil {
				return err
			}
			if ok && p.ID == id && p.Status == proposal.StatusOpen && visibleProposal(root, p) {
				result = map[string]any{"diff": proposal.FormatDiff(root, p), "stale": proposal.IsStale(root, p)}
			}
			return nil
		}
		open, err := proposal.List(root, false)
		if err != nil {
			return err
		}
		items := make([]map[string]string, 0, len(open))
		for _, p := range open {
			if visibleProposal(root, p) {
				items = append(items, map[string]string{"id": p.ID, "path": p.Path, "kind": p.Kind, "author": p.Author, "reason": p.Reason, "created_at": p.CreatedAt})
			}
		}
		result = map[string]any{"proposals": items}
		return nil
	})
	if err != nil {
		writeJSONError(w, 500, "store_error")
		return
	}
	if result == nil {
		writeJSONError(w, 404, "proposal_not_found")
		return
	}
	writeJSON(w, 200, result)
}

func (s *CloudServer) handleProposalDecision(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	if action != "approve" && action != "reject" {
		writeJSONError(w, 404, "not_found")
		return
	}
	s.mutateVault(w, r, func(tc *TenantContext) (any, string, error) {
		p, ok, err := proposal.Get(tc.VaultDir, id)
		if err != nil {
			return nil, "", err
		}
		if !ok || p.ID != id || !visibleProposal(tc.VaultDir, p) {
			return nil, "", &moveError{404, "proposal_not_found"}
		}
		if p.Status != proposal.StatusOpen {
			return nil, "", &moveError{409, "proposal_closed"}
		}
		if action == "approve" && p.Kind != "delete" && s.maxTenantBytes > 0 {
			used, err := TenantStorageBytes(tc.RootDir)
			if err != nil {
				return nil, "", err
			}
			if used+int64(len(p.Content)) > s.maxTenantBytes {
				return nil, "", &moveError{413, "quota_exceeded"}
			}
		}
		decided, err := proposal.Decide(tc.VaultDir, id, action, "User decision via Memtwig")
		if errors.Is(err, proposal.ErrStale) {
			return nil, "", &moveError{409, "proposal_stale"}
		}
		if err != nil {
			return nil, "", err
		}
		return map[string]string{"id": id, "status": decided.Status}, action + " proposal " + id, nil
	})
}
