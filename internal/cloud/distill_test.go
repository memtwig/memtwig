package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
)

const testDistillSecret = "sk-proj-1234567890abcdef123456"

// mockLLM is an OpenAI-compatible chat-completions server that answers by prompt kind and
// records every request body so tests can assert nothing sensitive leaves the tenant.
type mockLLM struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
	calls  map[string]int
}

func newMockLLM(t *testing.T) *mockLLM {
	t.Helper()
	m := &mockLLM{calls: map[string]int{}}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		prompt := ""
		if len(req.Messages) > 1 {
			prompt = req.Messages[1].Content
		}
		var content string
		kind := "other"
		switch {
		case strings.HasPrefix(prompt, "Read the conversations below"):
			kind = "preview"
			content = `{"profile":{"role":"Founder & Go engineer","summary":"Builds Memtwig, a cross-AI memory product.","expertise":["Go","Postgres"],"tools":["Neovim","Hetzner"],"languages":["Italian","English"]},
			"preferences":["Direct, concise answers in Italian","Prefers pure Go without CGO"],
			"projects":[{"name":"Memtwig Cloud","summary":"Hosted second brain over MCP; launching December.","status":"active","last_date":"2026-11-20","sources":[1]},
			            {"name":"Old Blog","summary":"Retired blog.","status":"done","sources":[2]}],
			"people":[{"name":"Giulia","relation":"cofounder"}]}`
		case strings.HasPrefix(prompt, "Extract typed atomic claims"):
			kind = "map"
			content = "```json\n" + `{"claims":[
				{"category":"project","entity":"Memtwig Cloud","claim":"Launch target is November 2026","event_date":"2026-10-01","confidence":0.9,"source":1},
				{"category":"project","entity":"Memtwig Cloud","claim":"Launch target moved to December 2026","event_date":"2026-11-20","confidence":0.9,"source":1},
				{"category":"project","entity":"Memtwig Cloud","claim":"Launch target moved to December 2026.","event_date":"2026-11-20","confidence":0.8,"source":1},
				{"category":"preference","entity":"answers","claim":"Prefers direct concise answers","event_date":"2026-11-02","confidence":0.8,"source":2},
				{"category":"person","entity":"Giulia","claim":"Giulia is the cofounder handling design","event_date":"2026-11-10","confidence":0.7,"source":1},
				{"category":"decision","entity":"stack","claim":"Decided to keep the engine pure Go with zero CGO","event_date":"2026-11-15","confidence":0.9,"source":1}
			]}` + "\n```"
		case strings.HasPrefix(prompt, "These are the user's own most recent"):
			kind = "obsidian"
			content = `{"profile":{"role":"Researcher","summary":"Writes about distributed systems.","expertise":["Raft"],"tools":["Obsidian"],"languages":["English"]},"preferences":["Long-form notes"],"projects":[],"people":[]}`
		case strings.HasPrefix(prompt, "Extract the durable profile from this pasted text"):
			kind = "paste"
			content = `{"profile":{"role":"Product designer","summary":"Designs onboarding flows."},"preferences":["Short bullet answers"],"projects":[{"name":"Onboarding Revamp","summary":"Redesign the signup flow."}],"people":[]}`
		default:
			content = `{}`
		}
		m.mu.Lock()
		m.bodies = append(m.bodies, string(raw))
		m.calls[kind]++
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": content}}},
		})
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockLLM) cfg() config.LLMConfig {
	return config.LLMConfig{Provider: "openai", Model: "gpt-5-nano", Endpoint: m.srv.URL, TimeoutMS: 5000}
}

func (m *mockLLM) count(kind string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[kind]
}

func (m *mockLLM) allBodies() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.bodies, "\n")
}

type claudeTestMsg struct {
	Sender string `json:"sender"`
	Text   string `json:"text"`
}

type claudeTestConv struct {
	Name         string          `json:"name"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
	ChatMessages []claudeTestMsg `json:"chat_messages"`
}

func claudeConvFixture(name, updated string, userTurns ...string) claudeTestConv {
	c := claudeTestConv{Name: name, CreatedAt: updated, UpdatedAt: updated}
	for i, u := range userTurns {
		c.ChatMessages = append(c.ChatMessages,
			claudeTestMsg{Sender: "human", Text: u},
			claudeTestMsg{Sender: "assistant", Text: fmt.Sprintf("Sure, noted point %d.", i+1)})
	}
	return c
}

// coldStartFixture returns a Claude export with 3 substantive chats and 5 throwaway ones.
func coldStartFixture(t *testing.T) []byte {
	t.Helper()
	convs := []claudeTestConv{
		claudeConvFixture("Memtwig cloud launch plan", "2026-11-20T10:00:00Z",
			"I'm the founder of Memtwig and I am planning our cloud launch for my team.",
			"Our pricing should stay simple; my key is "+testDistillSecret+" for the staging project.",
			"We decided to keep the engine pure Go, my cofounder Giulia agrees.",
			"Final decision: launch moves to December after the beta."),
		claudeConvFixture("How I like answers", "2026-11-02T09:00:00Z",
			"I prefer short direct answers in Italian, I am a backend developer.",
			"I use Neovim and I work mostly on Go services for my clients.",
			"Remember that I want no em dashes in my texts."),
		claudeConvFixture("Postgres migration for my project", "2026-10-15T09:00:00Z",
			"My project needs idempotent Postgres migrations for our customer database.",
			"We use pgx and our team deploys on Hetzner.",
			"I want migrations to run on every boot."),
		// Throwaway: one user turn, no personal signal.
		claudeConvFixture("Quick question", "2026-11-21T09:00:00Z", "What is the capital of Peru?"),
		// Throwaway: pure translation request.
		claudeConvFixture("Translate", "2026-11-22T09:00:00Z",
			"Translate this sentence to German: the weather is nice today.",
			"Now translate it to French as well.",
			"And Spanish."),
		// Throwaway: code/stacktrace dump without personal or project nouns.
		claudeConvFixture("panic", "2026-11-23T09:00:00Z",
			"```\npanic: runtime error: index out of range [3] with length 3\n\ngoroutine 1 [running]:\nmain.main()\n\t/tmp/x.go:8 +0x1d\nexit status 2\n```",
			"```\npanic: runtime error: invalid memory address or nil pointer dereference\ngoroutine 7 [running]:\n```",
			"```\nTraceback (most recent call last):\n  File \"a.py\", line 3, in <module>\nKeyError: 'x'\n```"),
		// Exact duplicate of the answers chat (re-exported thread).
		claudeConvFixture("How I like answers", "2026-11-02T09:00:00Z",
			"I prefer short direct answers in Italian, I am a backend developer.",
			"I use Neovim and I work mostly on Go services for my clients.",
			"Remember that I want no em dashes in my texts."),
		// Throwaway: short format request.
		claudeConvFixture("Format", "2026-11-24T09:00:00Z", "Format this list as a table please", "thanks"),
	}
	raw, err := json.Marshal(convs)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func toDistillConvs(t *testing.T, raw []byte) []*distillConv {
	t.Helper()
	res, err := parseConversationJSONStream(strings.NewReader(string(raw)), t.TempDir(), "claude", "imported", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return res.Convs
}

func TestDistillStage1SignalFilter(t *testing.T) {
	convs := toDistillConvs(t, coldStartFixture(t))
	kept, st := filterConversations(convs)
	if st.Total != 8 || st.Kept != 3 {
		t.Fatalf("expected 3 of 8 kept, got %+v", st)
	}
	if st.Short < 2 || st.Utility != 1 || st.Code != 1 || st.Duplicate != 1 {
		t.Fatalf("unexpected filter breakdown: %+v", st)
	}
	titles := map[string]bool{}
	for _, c := range kept {
		titles[c.Title] = true
	}
	for _, want := range []string{"Memtwig cloud launch plan", "How I like answers", "Postgres migration for my project"} {
		if !titles[want] {
			t.Fatalf("expected %q kept, got %v", want, titles)
		}
	}
	// A short chat with rich personal signal survives the <3 turns rule.
	rich := &distillConv{Title: "me", Updated: time.Now(), Turns: []convTurn{
		{Role: "User", Text: "I am a lawyer, my firm is in Milan, I prefer formal Italian and I use Notion for my clients."},
		{Role: "Assistant", Text: "Got it."},
	}}
	if k, _ := filterConversations([]*distillConv{rich}); len(k) != 1 {
		t.Fatalf("rich personal short chat must be kept")
	}
	// Ranking: most recent high-signal first.
	ranked := rankConversations(kept)
	if ranked[0].Title != "Memtwig cloud launch plan" {
		t.Fatalf("expected launch plan ranked first, got %q", ranked[0].Title)
	}
	// Secrets were redacted at parse time, before any distillation stage.
	for _, c := range convs {
		for _, turn := range c.Turns {
			if strings.Contains(turn.Text, testDistillSecret) {
				t.Fatalf("secret leaked into distill turns: %q", turn.Text)
			}
		}
	}
}

func TestSmartWindowTurnsKeepsHeadTailAndShortUserTurns(t *testing.T) {
	var turns []convTurn
	turns = append(turns, convTurn{Role: "User", Text: "OPENING: I am designing the billing system for my startup."})
	for i := 0; i < 40; i++ {
		turns = append(turns, convTurn{Role: "Assistant", Text: strings.Repeat(fmt.Sprintf("long assistant analysis %d ", i), 40)})
		if i == 20 {
			turns = append(turns, convTurn{Role: "User", Text: "MIDDLE-SHORT: use Stripe not Paddle."})
		}
		if i == 25 {
			turns = append(turns, convTurn{Role: "User", Text: "MIDDLE-LONG " + strings.Repeat("rambling context ", 80)})
		}
	}
	turns = append(turns, convTurn{Role: "User", Text: "FINAL DECISION: ship annual plans first, monthly later."})
	turns = append(turns, convTurn{Role: "Assistant", Text: "Agreed, annual plans first."})

	out, windowed := smartWindowTurns(turns, maxImportConvNoteBytes)
	if !windowed {
		t.Fatalf("expected long thread to be windowed")
	}
	if len(out) > maxImportConvNoteBytes {
		t.Fatalf("window exceeds cap: %d", len(out))
	}
	for _, want := range []string{"OPENING:", "MIDDLE-SHORT:", "FINAL DECISION:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("window lost %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "OPENING:") > strings.Index(out, "MIDDLE-SHORT:") || strings.Index(out, "MIDDLE-SHORT:") > strings.Index(out, "FINAL DECISION:") {
		t.Fatalf("window must stay chronological")
	}
	if strings.Contains(out, "MIDDLE-LONG") {
		t.Fatalf("long middle user turn should be elided")
	}

	// The quarantined raw note keeps the tail too (old behaviour cut at a 6 KB prefix).
	md, _ := formatConversationMarkdown("Billing", "claude", "2026-11-20", turns)
	if !strings.Contains(md, "FINAL DECISION:") || !strings.Contains(md, "status: archived") || !strings.Contains(md, "trust: imported") {
		t.Fatalf("raw note lost tail or quarantine headers:\n%s", md)
	}

	// Short threads are rendered whole.
	short := []convTurn{{Role: "User", Text: "hello there"}, {Role: "Assistant", Text: "hi"}}
	if s, w := smartWindowTurns(short, maxImportConvNoteBytes); w || !strings.Contains(s, "hello there") {
		t.Fatalf("short thread should not be windowed: %q", s)
	}
}

func TestDistillDedupClusterAndSupersede(t *testing.T) {
	src := &distillConv{Provider: "claude", Title: "x", RawPath: "imported/raw/claude/2026-11/x.md", Updated: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)}
	batch := []*distillConv{src}
	raw := []rawClaim{
		{Category: "project", Entity: "Memtwig Cloud", Claim: "Launch target is November 2026", EventDate: "2026-10-01", Confidence: 0.9, Source: 1},
		{Category: "project", Entity: "memtwig cloud", Claim: "Launch target moved to December 2026", EventDate: "2026-11-20", Confidence: 0.9, Source: 1},
		{Category: "project", Entity: "Memtwig Cloud", Claim: "Launch target moved to December 2026.", EventDate: "2026-11-20", Confidence: 0.8, Source: 1},
		{Category: "person", Entity: "Giulia", Claim: "Giulia is the cofounder", EventDate: "2026-11-10", Confidence: 0.8, Source: 1},
		{Category: "project", Entity: "Memtwig Cloud", Claim: "my key is " + testDistillSecret, EventDate: "not-a-date", Confidence: 0.9, Source: 1},
		{Category: "bogus", Entity: "", Claim: "", Source: 9},
	}
	var claims []*distillClaim
	for _, rc := range raw {
		if c := normalizeClaim(rc, batch); c != nil {
			claims = append(claims, c)
		}
	}
	deduped := dedupClaims(claims)
	clusters := clusterClaims(deduped)
	var project *distillCluster
	for _, cl := range clusters {
		if cl.RelPath == "projects/memtwig-cloud.md" {
			project = cl
		}
	}
	if project == nil {
		t.Fatalf("expected projects/memtwig-cloud.md cluster, got %+v", clusters)
	}
	auto := renderClusterAuto(project, "")
	if strings.Count(auto, "moved to December") != 1 {
		t.Fatalf("near-duplicate claims must collapse:\n%s", auto)
	}
	if strings.Contains(auto, testDistillSecret) {
		t.Fatalf("secret leaked into cluster note:\n%s", auto)
	}
	// Newer fact is current; the older launch target moves under Superseded.
	sup := strings.Index(auto, "## Superseded")
	if sup < 0 || strings.Index(auto, "moved to December") > sup || strings.Index(auto, "Launch target is November") < sup {
		t.Fatalf("older launch target should be superseded by the newer one:\n%s", auto)
	}
	if !strings.Contains(auto, "](../imported/raw/claude/2026-11/x.md)") {
		t.Fatalf("missing clickable provenance link:\n%s", auto)
	}
}

func TestColdStartDistillWithLLMEndToEnd(t *testing.T) {
	ctx := context.Background()
	llm := newMockLLM(t)
	srv, store, sess, tm, workers := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	workers.llm = llm.cfg()
	tenant, cookie := createImportTestUser(t, store, sess, "distill@example.com")

	// Pre-existing hand-written project note: user prose outside the auto section must survive.
	_, vaultDir, gitDir, _, err := tm.tenantDirs(tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := tm.EnsureTenant(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	userProse := "# Memtwig Cloud\n\nstatus: active\n\nMY OWN HANDWRITTEN NOTES STAY.\n"
	if err := os.MkdirAll(filepath.Join(vaultDir, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "projects", "memtwig-cloud.md"), []byte(userProse), 0o644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/imports?filename=conversations.json", strings.NewReader(string(coldStartFixture(t))))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://staging.memtwig.com")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("import status=%d body=%s", rec.Code, rec.Body.String())
	}
	var accepted struct {
		ImportID string `json:"import_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)

	if ok, err := workers.ProcessOnce(ctx, "w1"); !ok || err != nil {
		t.Fatalf("ProcessOnce ok=%v err=%v", ok, err)
	}
	ij, err := store.GetImportJob(ctx, tenant.ID, accepted.ImportID)
	if err != nil {
		t.Fatal(err)
	}
	if ij.Status != "completed" || ij.FilesTotal != 8 {
		t.Fatalf("unexpected import job: %+v", ij)
	}
	if llm.count("preview") != 1 || llm.count("map") != 1 {
		t.Fatalf("expected 1 preview + 1 map batch, got %+v", llm.calls)
	}
	if body := llm.allBodies(); strings.Contains(body, testDistillSecret) {
		t.Fatalf("secret reached the LLM")
	}
	if strings.Contains(llm.allBodies(), "capital of Peru") {
		t.Fatalf("throwaway chat reached the LLM")
	}

	read := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(vaultDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	profile := read("persona/profile.md")
	if !strings.Contains(profile, curator.ProfileAutoStartMarker) || !strings.Contains(profile, "Founder & Go engineer") || !strings.Contains(profile, "Giulia") {
		t.Fatalf("profile not distilled:\n%s", profile)
	}
	prefs := read("persona/preferences.md")
	if !strings.Contains(prefs, "Prefers pure Go without CGO") || !strings.Contains(prefs, "Prefers direct concise answers") {
		t.Fatalf("preferences missing preview or full-history items:\n%s", prefs)
	}
	project := read("projects/memtwig-cloud.md")
	if !strings.Contains(project, "MY OWN HANDWRITTEN NOTES STAY.") {
		t.Fatalf("user prose was overwritten:\n%s", project)
	}
	if !strings.Contains(project, "](../imported/raw/claude/2026-11/memtwig-cloud-launch-plan.md)") {
		t.Fatalf("project lacks provenance link:\n%s", project)
	}
	if !strings.Contains(project, "moved to December") || strings.Count(project, "moved to December 2026") != 1 {
		t.Fatalf("project timeline not deduplicated:\n%s", project)
	}
	if _, err := os.Stat(filepath.Join(vaultDir, "projects", "old-blog.md")); err == nil {
		t.Fatalf("done projects must not become active notes")
	}
	people := read("people/giulia.md")
	if !strings.Contains(people, "trust: agent") || !strings.Contains(people, "status: active") {
		t.Fatalf("people note lacks headers:\n%s", people)
	}
	decisions := read("decisions/2026-11.md")
	if !strings.Contains(decisions, "pure Go with zero CGO") {
		t.Fatalf("decision not reduced:\n%s", decisions)
	}
	raw := read("imported/raw/claude/2026-11/memtwig-cloud-launch-plan.md")
	if !strings.Contains(raw, "status: archived") || !strings.Contains(raw, "trust: imported") || strings.Contains(raw, testDistillSecret) {
		t.Fatalf("raw transcript not quarantined/redacted:\n%s", raw)
	}

	logOut, err := runGit(ctx, gitDir, vaultDir, "log", "-n", "3", "--format=%s")
	if err != nil {
		t.Fatal(err)
	}
	subjects := strings.Split(strings.TrimSpace(logOut), "\n")
	if len(subjects) != 3 || !strings.HasPrefix(subjects[0], "import-distill: Claude (") || !strings.Contains(subjects[0], "from 3 chats)") ||
		!strings.HasPrefix(subjects[1], "import-distill: Claude preview") || !strings.HasPrefix(subjects[2], "import: claude_json") {
		t.Fatalf("unexpected commit sequence: %q", subjects)
	}
}

func TestColdStartReadyPreviewProgression(t *testing.T) {
	ctx := context.Background()
	llm := newMockLLM(t)
	_, store, sess, tm, workers := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	workers.llm = llm.cfg()
	tenant, _ := createImportTestUser(t, store, sess, "preview@example.com")
	if err := tm.EnsureTenant(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	_, vaultDir, _, _, _ := tm.tenantDirs(tenant.ID)
	convs := toDistillConvs(t, coldStartFixture(t))

	var previewSeen bool
	var mapCallsAtPreview int
	out, err := workers.runConversationDistill(ctx, tenant.ID, "claude", convs, func(string) {}, func(o distillOutcome) {
		previewSeen = true
		mapCallsAtPreview = llm.count("map")
		// The profile and top projects are already on disk while Stage 3 has not started.
		if _, err := os.Stat(filepath.Join(vaultDir, "persona", "profile.md")); err != nil {
			t.Errorf("profile not written at ready_preview: %v", err)
		}
		if len(o.PreviewNotes) < 3 {
			t.Errorf("expected profile+preferences+project at preview, got %v", o.PreviewNotes)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !previewSeen || mapCallsAtPreview != 0 {
		t.Fatalf("preview must land before Stage 3 (seen=%v mapCalls=%d)", previewSeen, mapCallsAtPreview)
	}
	if len(out.FullNotes) == 0 {
		t.Fatalf("Stage 3 wrote no notes")
	}
}

func TestColdStartOfflineNoneMode(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, workers := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	workers.llm = config.LLMConfig{Provider: "none"}
	tenant, cookie := createImportTestUser(t, store, sess, "offline@example.com")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/imports?filename=conversations.json", strings.NewReader(string(coldStartFixture(t))))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://staging.memtwig.com")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("import status=%d", rec.Code)
	}
	var accepted struct {
		ImportID string `json:"import_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	if ok, err := workers.ProcessOnce(ctx, "w1"); !ok || err != nil {
		t.Fatalf("ProcessOnce ok=%v err=%v", ok, err)
	}
	ij, _ := store.GetImportJob(ctx, tenant.ID, accepted.ImportID)
	if ij.Status != "completed" || ij.ErrorMessage != "" {
		t.Fatalf("offline import must complete cleanly: %+v", ij)
	}
	for _, w := range ij.Warnings {
		if strings.Contains(w, "stopped early") {
			t.Fatalf("offline distill errored: %v", ij.Warnings)
		}
	}
	_, vaultDir, gitDir, _, _ := tm.tenantDirs(tenant.ID)
	profile, err := os.ReadFile(filepath.Join(vaultDir, "persona", "profile.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(profile), "Imported context (Claude") || !strings.Contains(string(profile), "3 substantive conversations") ||
		!strings.Contains(string(profile), "](../imported/raw/claude/") {
		t.Fatalf("offline profile summary missing:\n%s", profile)
	}
	topics, err := os.ReadFile(filepath.Join(vaultDir, "imported", "topics-claude.md"))
	if err != nil || !strings.Contains(string(topics), "](raw/claude/") {
		t.Fatalf("offline topic index missing: %v\n%s", err, topics)
	}
	logOut, _ := runGit(ctx, gitDir, vaultDir, "log", "-n", "1", "--format=%s")
	if !strings.HasPrefix(strings.TrimSpace(logOut), "import-distill: Claude preview") {
		t.Fatalf("unexpected last commit %q", logOut)
	}
}

func TestObsidianProfileBootstrapNonDestructive(t *testing.T) {
	ctx := context.Background()
	llm := newMockLLM(t)
	srv, store, sess, tm, workers := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	workers.llm = llm.cfg()
	tenant, cookie := createImportTestUser(t, store, sess, "obsidian-boot@example.com")

	hub := "# Raft notes\n\nSee [[consensus]] and [[logs]] and [[snapshots]].\n"
	zipBytes := buildTestZIP(t, []zipTestEntry{
		{Name: ".obsidian/app.json", Body: []byte("{}")},
		{Name: "research/raft.md", Body: []byte(hub)},
		{Name: "research/consensus.md", Body: []byte("# Consensus\n\nMy own prose about Paxos. Token " + testDistillSecret + "\n")},
	})
	body, ct := makeMultipartUpload(t, "file", "vault.zip", zipBytes, "root")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/imports", body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Origin", "https://staging.memtwig.com")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("import status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ok, err := workers.ProcessOnce(ctx, "w1"); !ok || err != nil {
		t.Fatalf("ProcessOnce ok=%v err=%v", ok, err)
	}
	_, vaultDir, _, _, _ := tm.tenantDirs(tenant.ID)

	// Folder topology preserved, prose untouched apart from trust header + redaction.
	raft, err := os.ReadFile(filepath.Join(vaultDir, "research", "raft.md"))
	if err != nil || !strings.Contains(string(raft), "See [[consensus]] and [[logs]] and [[snapshots]].") {
		t.Fatalf("hub note altered: %v\n%s", err, raft)
	}
	cons, _ := os.ReadFile(filepath.Join(vaultDir, "research", "consensus.md"))
	if strings.Contains(string(cons), testDistillSecret) || !strings.Contains(string(cons), "My own prose about Paxos.") {
		t.Fatalf("consensus note not redacted or altered:\n%s", cons)
	}
	if llm.count("obsidian") != 1 || llm.count("map") != 0 || llm.count("preview") != 0 {
		t.Fatalf("expected exactly one lightweight bootstrap pass, got %+v", llm.calls)
	}
	if strings.Contains(llm.allBodies(), testDistillSecret) {
		t.Fatalf("secret reached the LLM")
	}
	profile, err := os.ReadFile(filepath.Join(vaultDir, "persona", "profile.md"))
	if err != nil || !strings.Contains(string(profile), "Researcher") || !strings.Contains(string(profile), curator.ProfileAutoStartMarker) {
		t.Fatalf("profile auto section missing: %v\n%s", err, profile)
	}

	// A locked profile is never touched by a second import.
	locked := "# Me\n\n" + curator.ProfileLockMarker + "\nHAND WRITTEN\n"
	if err := os.WriteFile(filepath.Join(vaultDir, "persona", "profile.md"), []byte(locked), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := workers.runMarkdownProfileBootstrap(ctx, tenant.ID, ImportSourceObsidianZIP, []preparedImportNote{{RelPath: "research/raft.md", Content: hub, Modified: time.Now()}}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(vaultDir, "persona", "profile.md"))
	if string(after) != locked {
		t.Fatalf("locked profile modified:\n%s", after)
	}
}

func TestDistillChatJSONOpenRouterZDRReasoning(t *testing.T) {
	t.Setenv("MEMTWIG_TEST_OPENROUTER_KEY", "sk-or-test")
	var mu sync.Mutex
	var gotHeader http.Header
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotHeader = r.Header.Clone()
		gotBody = raw
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": `{"ok":true}`}}},
		})
	}))
	defer ts.Close()

	got, err := distillChatJSON(context.Background(), config.LLMConfig{
		Provider:          "openrouter",
		Endpoint:          ts.URL,
		Model:             "meta/muse-ember-1.1",
		APIKeyEnv:         "MEMTWIG_TEST_OPENROUTER_KEY",
		TimeoutMS:         5000,
		ReasoningEffort:   "minimal",
		ZeroDataRetention: true,
	}, "system", "prompt")
	if err != nil {
		t.Fatal(err)
	}
	if got != `{"ok":true}` {
		t.Fatalf("content = %q", got)
	}

	mu.Lock()
	header, body := gotHeader, gotBody
	mu.Unlock()
	if h := header.Get("HTTP-Referer"); h != "https://memtwig.com" {
		t.Fatalf("HTTP-Referer = %q, want https://memtwig.com", h)
	}
	if h := header.Get("X-Title"); h != "memtwig" {
		t.Fatalf("X-Title = %q, want memtwig", h)
	}
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode captured request: %v (%s)", err, body)
	}
	if req["model"] != "meta/muse-ember-1.1" {
		t.Fatalf("model = %v", req["model"])
	}
	if req["temperature"] != float64(0) {
		t.Fatalf("temperature = %v, want 0", req["temperature"])
	}
	rf, _ := req["response_format"].(map[string]any)
	if rf["type"] != "json_object" {
		t.Fatalf("response_format = %v, want json_object", req["response_format"])
	}
	prov, _ := req["provider"].(map[string]any)
	if prov["data_collection"] != "deny" || prov["zdr"] != true {
		t.Fatalf("provider = %v, want data_collection=deny zdr=true", req["provider"])
	}
	reasoning, _ := req["reasoning"].(map[string]any)
	if reasoning["effort"] != "minimal" {
		t.Fatalf("reasoning = %v, want effort=minimal", req["reasoning"])
	}
}

func TestDistillChatJSONOllamaOmitsResponseFormat(t *testing.T) {
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": `{"ok":true}`}}},
		})
	}))
	defer ts.Close()

	if _, err := distillChatJSON(context.Background(), config.LLMConfig{
		Provider:  "ollama",
		Endpoint:  ts.URL,
		Model:     "llama3.2",
		TimeoutMS: 5000,
	}, "system", "prompt"); err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(gotBody, &req); err != nil {
		t.Fatal(err)
	}
	if _, ok := req["response_format"]; ok {
		t.Fatalf("ollama request must not carry response_format: %s", gotBody)
	}
}

func TestLLMCallTimeoutDefaultsAndConfig(t *testing.T) {
	if got := (&WorkerPool{}).llmCallTimeout(); got != 30*time.Second {
		t.Fatalf("default llmCallTimeout = %v, want 30s", got)
	}
	p := &WorkerPool{llm: config.LLMConfig{TimeoutMS: 45000}}
	if got := p.llmCallTimeout(); got != 45*time.Second {
		t.Fatalf("configured llmCallTimeout = %v, want 45s", got)
	}
}
