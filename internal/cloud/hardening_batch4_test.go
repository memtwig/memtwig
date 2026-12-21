package cloud

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestBatch4PrivateEpisodePathAndFilter(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"private/diary.md", true},
		{".episodes/private.jsonl", true},
		{".episodes/private-health.jsonl", true},
		{".episodes/Private_Notes.jsonl", true},
		{".episodes/default.jsonl", false},
		{"projects/app.md", false},
	}
	for _, tc := range cases {
		if got := isPrivatePath(tc.path); got != tc.want {
			t.Errorf("isPrivatePath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	if !containsPrivatePathRef(`{"path":".episodes/private-health.jsonl"}`) {
		t.Fatalf("expected rePrivatePathRef to match .episodes/private-health.jsonl")
	}

	if !privateMCPTarget("memory_episode_timeline", map[string]any{"scope": "private-health"}, "") {
		t.Fatalf("expected privateMCPTarget to reject memory_episode_timeline on private-health")
	}
	if !privateMCPTarget("episode", map[string]any{"action": "timeline", "scope": "Private"}, "") {
		t.Fatalf("expected privateMCPTarget to reject episode on Private")
	}
	if !privateMCPTarget("remember", map[string]any{"kind": "episode", "topic": "private-health", "content": "x"}, "") {
		t.Fatalf("expected privateMCPTarget to reject remember(kind=episode, topic=private-health)")
	}
	if privateMCPTarget("episode", map[string]any{"action": "timeline", "scope": "default"}, "") {
		t.Fatalf("expected privateMCPTarget to allow default scope")
	}
}

func TestBatch4MarkdownProfileBootstrapSkipsPrivateNotes(t *testing.T) {
	now := time.Now().UTC()
	notes := []preparedImportNote{
		{RelPath: "private/secrets.md", Content: "top secret medical token XYZ999", Modified: now},
		{RelPath: "projects/memtwig.md", Content: "Public project notes about [[memtwig]]", Modified: now.Add(-time.Hour)},
	}
	top := selectHubNotes(notes, 10)
	if len(top) != 1 || top[0].RelPath != "projects/memtwig.md" {
		t.Fatalf("selectHubNotes leaked private note: %+v", top)
	}
	summary := offlineVaultSummary("Obsidian vault", notes, notes)
	if strings.Contains(summary, "private") || strings.Contains(summary, "secrets") {
		t.Fatalf("offlineVaultSummary leaked private note: %s", summary)
	}
	if !strings.Contains(summary, "1 notes imported") {
		t.Fatalf("expected public note count (1) in summary, got: %s", summary)
	}
}

func TestBatch4UpdateTenantPlanStatusPreservesSuspendedAndDeleted(t *testing.T) {
	ctx := context.Background()
	st := NewMemStore()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	_, tenant, err := st.CreateUserWithTenant(ctx, "susp@example.com", "Suspended", 10, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateTenantPlanStatus(ctx, tenant.ID, "", "suspended", nil, now); err != nil {
		t.Fatal(err)
	}
	// Simulate late billing webhook trying to reactivate or downgrade to readonly.
	if err := st.UpdateTenantPlanStatus(ctx, tenant.ID, "personal", "active", nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetTenantByID(ctx, tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "suspended" {
		t.Fatalf("suspended tenant was reactivated to %q by billing update", got.Status)
	}
	// Explicit transition suspended -> deleted must still work.
	if err := st.UpdateTenantPlanStatus(ctx, tenant.ID, "", "deleted", nil, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetTenantByID(ctx, tenant.ID)
	if got.Status != "deleted" {
		t.Fatalf("expected explicit deleted transition, got %q", got.Status)
	}
}

func TestBatch4ClaimNextJobDoesNotReclaimExhaustedStaleJobs(t *testing.T) {
	ctx := context.Background()
	st := NewMemStore()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	_, err := st.EnqueueJob(ctx, Job{
		ID:          "job-poison",
		TenantID:    "t1",
		Kind:        "import",
		Status:      "queued",
		MaxAttempts: 1,
		RunAfter:    now,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
	if err != nil {
		t.Fatal(err)
	}
	j, ok, err := st.ClaimNextJob(ctx, "w1", []string{"import"}, 5*time.Minute, now)
	if err != nil || !ok || j.Attempts != 1 {
		t.Fatalf("first claim failed: ok=%v attempts=%d err=%v", ok, j.Attempts, err)
	}
	// Simulate worker crash: lease expires after 10 minutes; attempts == max_attempts == 1.
	_, ok, err = st.ClaimNextJob(ctx, "w2", []string{"import"}, 5*time.Minute, now.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatalf("exhausted stale job (attempts=1, max_attempts=1) was reclaimed in an infinite loop")
	}
}

func TestBatch4MoveNoteEncodesSpacesInMarkdownLinks(t *testing.T) {
	root := t.TempDir()
	writeVaultFile(t, root, "projects/alpha.md", "# Alpha\n")
	writeVaultFile(t, root, "home.md", "# Home\n\nSee [Alpha](projects/alpha.md).\n")

	if _, err := moveNote(root, "projects/alpha.md", "projects/alpha two.md"); err != nil {
		t.Fatal(err)
	}
	got := readVaultFile(t, root, "home.md")
	if !strings.Contains(got, "[Alpha](projects/alpha%20two.md)") {
		t.Fatalf("expected percent-encoded space in rewritten markdown link, got:\n%s", got)
	}
}
