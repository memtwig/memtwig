package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/eval"
)

// SuiteLongMemEval is the LongMemEval_S retrieval adapter.
const SuiteLongMemEval = "longmemeval"

// LMETurn is one chat turn of a LongMemEval haystack session.
type LMETurn struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	HasAnswer bool   `json:"has_answer,omitempty"`
}

// LMEQuestion mirrors one entry of longmemeval_s.json (xiaowu0162/LongMemEval).
type LMEQuestion struct {
	QuestionID         string      `json:"question_id"`
	QuestionType       string      `json:"question_type"`
	Question           string      `json:"question"`
	QuestionDate       string      `json:"question_date"`
	HaystackSessionIDs []string    `json:"haystack_session_ids"`
	HaystackDates      []string    `json:"haystack_dates"`
	HaystackSessions   [][]LMETurn `json:"haystack_sessions"`
	AnswerSessionIDs   []string    `json:"answer_session_ids"`
}

// IsAbstention reports LongMemEval's unanswerable variants (question_id ends in _abs):
// they have no gold evidence, so they are excluded from retrieval recall.
func (q LMEQuestion) IsAbstention() bool { return strings.HasSuffix(q.QuestionID, "_abs") }

// RunLongMemEval streams dataPath, partitions questions with DevSet (50 dev / 450
// heldout on the official 500), and for every selected question indexes its own haystack
// as one Markdown note per session, then queries it through eval.Harness.
func RunLongMemEval(ctx context.Context, dataPath, split string, opts eval.Options) (*eval.SuiteResult, error) {
	split, err := ValidateSplit(split)
	if err != nil {
		return nil, err
	}
	if dataPath == "" {
		return nil, fmt.Errorf("longmemeval needs --data <longmemeval_s.json> (download from github.com/xiaowu0162/LongMemEval)")
	}
	nopts, err := opts.Normalize()
	if err != nil {
		return nil, err
	}
	start := time.Now()
	ids, err := streamIDs(dataPath, func(raw json.RawMessage) (string, error) {
		var q struct {
			ID string `json:"question_id"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.ID == "" {
			return "", fmt.Errorf("longmemeval: entry without question_id")
		}
		return q.ID, nil
	})
	if err != nil {
		return nil, err
	}
	dev := DevSet(ids)
	acc := newAccumulator()
	res := &eval.SuiteResult{Suite: SuiteLongMemEval, Mode: nopts.Mode, Embeddings: nopts.Embeddings, Split: split, TopK: nopts.TopK,
		Metrics: map[string]float64{}, Categories: map[string]map[string]float64{}}

	err = streamArray(dataPath, func(dec *json.Decoder) error {
		var q LMEQuestion
		if err := dec.Decode(&q); err != nil {
			return fmt.Errorf("longmemeval: %w", err)
		}
		if !inSplit(split, q.QuestionID, dev) {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if q.IsAbstention() || len(q.AnswerSessionIDs) == 0 {
			acc.skipped["abstention"]++
			return nil
		}
		h, err := eval.NewHarness(ctx, opts, func(dir string) error { return writeLMEHaystack(dir, q) })
		if err != nil {
			return fmt.Errorf("question %s: %w", q.QuestionID, err)
		}
		defer h.Close()
		r, err := h.Retrieve(ctx, q.Question, false)
		if err != nil {
			return fmt.Errorf("question %s: %w", q.QuestionID, err)
		}
		gold := make([]string, 0, len(q.AnswerSessionIDs))
		for _, sid := range q.AnswerSessionIDs {
			gold = append(gold, lmeNotePath(sid))
		}
		acc.add(q.QuestionType, r, gold)
		return nil
	})
	if err != nil {
		return nil, err
	}
	acc.into(res)
	res.Metrics["dev_questions"] = float64(len(dev))
	res.Metrics["total_questions"] = float64(len(ids))
	res.DurationMs = float64(time.Since(start).Microseconds()) / 1000
	return res, nil
}

func lmeNotePath(sessionID string) string { return "sessions/" + slug(sessionID) + ".md" }

// writeLMEHaystack writes one note per haystack session, dated with its session date.
func writeLMEHaystack(dir string, q LMEQuestion) error {
	for i, sess := range q.HaystackSessions {
		sid := fmt.Sprintf("session-%d", i)
		if i < len(q.HaystackSessionIDs) {
			sid = q.HaystackSessionIDs[i]
		}
		date := ""
		if i < len(q.HaystackDates) {
			date = q.HaystackDates[i]
		}
		var sb strings.Builder
		sb.WriteString("---\nstatus: active\n")
		if d := isoDate(date); d != "" {
			sb.WriteString("updated: " + d + "\n")
		}
		sb.WriteString("---\n")
		fmt.Fprintf(&sb, "# Chat session %s\n\nDate: %s\n\n", sid, date)
		for _, t := range sess {
			fmt.Fprintf(&sb, "**%s**: %s\n\n", t.Role, strings.TrimSpace(t.Content))
		}
		abs := filepath.Join(dir, filepath.FromSlash(lmeNotePath(sid)))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(abs, []byte(sb.String()), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// isoDate extracts YYYY-MM-DD from LongMemEval dates like "2023/05/20 (Sat) 02:21".
func isoDate(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 10 && (s[4] == '/' || s[4] == '-') && (s[7] == '/' || s[7] == '-') {
		return s[0:4] + "-" + s[5:7] + "-" + s[8:10]
	}
	return ""
}
