package eval

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

// Fixtures holds every committed benchmark pack.
//
//go:embed fixtures
var Fixtures embed.FS

const (
	vaultITENRoot   = "fixtures/vault_it_en/vault"
	vaultITENQuery  = "fixtures/vault_it_en/queries.json"
	curatorRoot     = "fixtures/curator_conflicts/vault"
	curatorPairs    = "fixtures/curator_conflicts/pairs.json"
	securityPayload = "fixtures/security_redteam/payloads.json"
)

// Query categories of the vault-it-en pack.
const (
	CatExactEntity      = "exact_entity"
	CatElision          = "italian_elision_morphology"
	CatParaphrase       = "semantic_paraphrase"
	CatMultiHop         = "multi_hop_link"
	CatTemporal         = "temporal_freshness"
	CatHistorical       = "historical_archive"
	CatPersona          = "persona_timeless"
	CatAbstention       = "abstention_negative"
	CatHookCourtesy     = "hook_courtesy_vs_substantive"
	minVaultITENQueries = 120
)

// KnownCategories lists every valid vault-it-en category.
var KnownCategories = []string{CatExactEntity, CatElision, CatParaphrase, CatMultiHop, CatTemporal, CatHistorical, CatPersona, CatAbstention, CatHookCourtesy}

// GoldQuery is one labelled query.
type GoldQuery struct {
	ID          string   `json:"id"`
	Category    string   `json:"category"`
	Lang        string   `json:"lang"`
	Query       string   `json:"query"`
	Gold        []string `json:"gold,omitempty"`
	Distractors []string `json:"distractors,omitempty"`
	ExpectSkip  bool     `json:"expect_skip,omitempty"`
}

// LoadVaultITENQueries loads and validates the committed gold queries against the fixture vault.
func LoadVaultITENQueries() ([]GoldQuery, error) {
	b, err := Fixtures.ReadFile(vaultITENQuery)
	if err != nil {
		return nil, err
	}
	var qs []GoldQuery
	if err := json.Unmarshal(b, &qs); err != nil {
		return nil, fmt.Errorf("parse %s: %w", vaultITENQuery, err)
	}
	notes, err := FixtureNotePaths(vaultITENRoot)
	if err != nil {
		return nil, err
	}
	if err := ValidateQueries(qs, notes); err != nil {
		return nil, err
	}
	return qs, nil
}

// FixtureNotePaths lists vault-relative .md paths under an embedded fixture root.
func FixtureNotePaths(root string) (map[string]bool, error) {
	out := map[string]bool{}
	err := fs.WalkDir(Fixtures, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".md") {
			out[strings.TrimPrefix(p, root+"/")] = true
		}
		return nil
	})
	return out, err
}

// ValidateQueries enforces unique ids, known categories, and gold/distractor paths that exist.
func ValidateQueries(qs []GoldQuery, notes map[string]bool) error {
	cats := map[string]bool{}
	for _, c := range KnownCategories {
		cats[c] = true
	}
	seen := map[string]bool{}
	var problems []string
	for _, q := range qs {
		if q.ID == "" || seen[q.ID] {
			problems = append(problems, fmt.Sprintf("duplicate or empty id %q", q.ID))
		}
		seen[q.ID] = true
		if !cats[q.Category] {
			problems = append(problems, fmt.Sprintf("%s: unknown category %q", q.ID, q.Category))
		}
		if strings.TrimSpace(q.Query) == "" {
			problems = append(problems, q.ID+": empty query")
		}
		switch {
		case q.Category == CatAbstention && len(q.Gold) > 0:
			problems = append(problems, q.ID+": abstention query must have no gold")
		case q.Category != CatAbstention && !q.ExpectSkip && len(q.Gold) == 0:
			problems = append(problems, q.ID+": missing gold")
		case q.Category == CatTemporal && len(q.Distractors) == 0:
			problems = append(problems, q.ID+": temporal query needs distractors")
		}
		for _, p := range append(append([]string{}, q.Gold...), q.Distractors...) {
			if !notes[p] {
				problems = append(problems, fmt.Sprintf("%s: path %q not in fixture vault", q.ID, p))
			}
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return fmt.Errorf("invalid gold queries:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}
