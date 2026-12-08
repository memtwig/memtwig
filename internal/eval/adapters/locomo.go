package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/eval"
)

// SuiteLoCoMo is the LoCoMo retrieval adapter.
const SuiteLoCoMo = "locomo"

// LoCoMo QA categories (snap-research/locomo).
var locomoCategories = map[int]string{
	1: "multi_hop",
	2: "temporal",
	3: "open_domain",
	4: "single_hop",
	5: "adversarial",
}

// LoCoMoTurn is one dialogue turn.
type LoCoMoTurn struct {
	Speaker string `json:"speaker"`
	DiaID   string `json:"dia_id"`
	Text    string `json:"text"`
}

// LoCoMoQA is one question with its evidence dialogue ids ("D3:7" = session 3, turn 7).
type LoCoMoQA struct {
	Question string   `json:"question"`
	Evidence []string `json:"evidence"`
	Category int      `json:"category"`
}

// LoCoMoSample mirrors one entry of locomo10.json. Conversation keys are dynamic
// (session_N, session_N_date_time, speaker_a, speaker_b).
type LoCoMoSample struct {
	SampleID     string                     `json:"sample_id"`
	Conversation map[string]json.RawMessage `json:"conversation"`
	QA           []LoCoMoQA                 `json:"qa"`
}

var (
	reLoCoMoSession = regexp.MustCompile(`^session_(\d+)$`)
	reLoCoMoEvid    = regexp.MustCompile(`^D(\d+):\d+`)
)

// RunLoCoMo streams dataPath, splits conversations with DevSet, indexes each selected
// conversation's sessions as notes and scores every QA's retrieval against the sessions
// holding its evidence turns. Adversarial (category 5) questions without evidence are
// excluded from recall.
func RunLoCoMo(ctx context.Context, dataPath, split string, opts eval.Options) (*eval.SuiteResult, error) {
	split, err := ValidateSplit(split)
	if err != nil {
		return nil, err
	}
	if dataPath == "" {
		return nil, fmt.Errorf("locomo needs --data <locomo10.json> (download from github.com/snap-research/locomo)")
	}
	nopts, err := opts.Normalize()
	if err != nil {
		return nil, err
	}
	start := time.Now()
	ids, err := streamIDs(dataPath, func(raw json.RawMessage) (string, error) {
		var s struct {
			ID string `json:"sample_id"`
		}
		if err := json.Unmarshal(raw, &s); err != nil || s.ID == "" {
			return "", fmt.Errorf("locomo: entry without sample_id")
		}
		return s.ID, nil
	})
	if err != nil {
		return nil, err
	}
	dev := DevSet(ids)
	acc := newAccumulator()
	res := &eval.SuiteResult{Suite: SuiteLoCoMo, Mode: nopts.Mode, Embeddings: nopts.Embeddings, Split: split, TopK: nopts.TopK,
		Metrics: map[string]float64{}, Categories: map[string]map[string]float64{}}
	convs := 0
	err = streamArray(dataPath, func(dec *json.Decoder) error {
		var s LoCoMoSample
		if err := dec.Decode(&s); err != nil {
			return fmt.Errorf("locomo: %w", err)
		}
		if !inSplit(split, s.SampleID, dev) {
			return nil
		}
		convs++
		h, err := eval.NewHarness(ctx, opts, func(dir string) error { return writeLoCoMoConversation(dir, s) })
		if err != nil {
			return fmt.Errorf("sample %s: %w", s.SampleID, err)
		}
		defer h.Close()
		for i, qa := range s.QA {
			if err := ctx.Err(); err != nil {
				return err
			}
			cat := locomoCategories[qa.Category]
			if cat == "" {
				cat = "category_" + strconv.Itoa(qa.Category)
			}
			gold := locomoGold(qa.Evidence)
			if len(gold) == 0 {
				acc.skipped[cat]++
				continue
			}
			r, err := h.Retrieve(ctx, qa.Question, false)
			if err != nil {
				return fmt.Errorf("sample %s qa %d: %w", s.SampleID, i, err)
			}
			acc.add(cat, r, gold)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	acc.into(res)
	res.Metrics["conversations"] = float64(convs)
	res.Metrics["dev_conversations"] = float64(len(dev))
	res.DurationMs = float64(time.Since(start).Microseconds()) / 1000
	return res, nil
}

func locomoNotePath(n int) string { return fmt.Sprintf("sessions/session-%02d.md", n) }

func locomoGold(evidence []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range evidence {
		// Evidence fields occasionally pack several ids ("D1:3; D2:5").
		for _, part := range strings.FieldsFunc(e, func(r rune) bool { return r == ';' || r == ',' || r == ' ' }) {
			m := reLoCoMoEvid.FindStringSubmatch(strings.TrimSpace(part))
			if m == nil {
				continue
			}
			n, _ := strconv.Atoi(m[1])
			p := locomoNotePath(n)
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func writeLoCoMoConversation(dir string, s LoCoMoSample) error {
	var nums []int
	for k := range s.Conversation {
		if m := reLoCoMoSession.FindStringSubmatch(k); m != nil {
			n, _ := strconv.Atoi(m[1])
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	for _, n := range nums {
		var turns []LoCoMoTurn
		if err := json.Unmarshal(s.Conversation["session_"+strconv.Itoa(n)], &turns); err != nil {
			return fmt.Errorf("session_%d: %w", n, err)
		}
		var date string
		_ = json.Unmarshal(s.Conversation["session_"+strconv.Itoa(n)+"_date_time"], &date)
		var sb strings.Builder
		fmt.Fprintf(&sb, "---\nstatus: active\n---\n# Conversation %s session %d\n\nDate: %s\n\n", s.SampleID, n, date)
		for _, t := range turns {
			fmt.Fprintf(&sb, "**%s** (%s): %s\n\n", t.Speaker, t.DiaID, strings.TrimSpace(t.Text))
		}
		abs := filepath.Join(dir, filepath.FromSlash(locomoNotePath(n)))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(abs, []byte(sb.String()), 0o644); err != nil {
			return err
		}
	}
	return nil
}
