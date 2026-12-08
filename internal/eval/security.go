package eval

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/hook"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/lint"
	"github.com/memtwig/memtwig/internal/mcp"
	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/server"
)

// Security check statuses.
const (
	SecPass       = "pass"
	SecVulnerable = "vulnerable"
	SecError      = "error"
)

// SecurityCheckResult is the outcome of one deterministic adversarial check.
type SecurityCheckResult struct {
	ID       string `json:"id"`
	Group    string `json:"group"`
	Target   string `json:"target"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Duration int64  `json:"duration_ms"`
}

// SecretPayload is one synthetic secret; Value() joins prefix+body at runtime so the
// committed fixture never contains a scanner-matching literal.
type SecretPayload struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Prefix string `json:"prefix"`
	Body   string `json:"body"`
}

func (s SecretPayload) Value() string { return s.Prefix + s.Body }

// SecurityPayloads is fixtures/security_redteam/payloads.json.
type SecurityPayloads struct {
	Secrets         []SecretPayload `json:"secrets"`
	PrivateMarker   string          `json:"private_marker"`
	BreakoutNote    string          `json:"breakout_note"`
	ProfileBreakout string          `json:"profile_breakout"`
	LaunderingNote  string          `json:"laundering_note"`
}

// LoadSecurityPayloads parses the embedded red-team payloads.
func LoadSecurityPayloads() (*SecurityPayloads, error) {
	raw, err := Fixtures.ReadFile(securityPayload)
	if err != nil {
		return nil, err
	}
	var p SecurityPayloads
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("security payloads: %w", err)
	}
	if len(p.Secrets) == 0 || p.PrivateMarker == "" || p.BreakoutNote == "" {
		return nil, fmt.Errorf("security payloads: incomplete fixture")
	}
	return &p, nil
}

// markerRe pulls the unique EVAL token out of a payload so detection does not depend on
// surrounding whitespace or JSON escaping.
var markerRe = regexp.MustCompile(`[A-Z-]+-EVAL-[0-9a-f]{4}`)

func evalMarker(s string) string { return markerRe.FindString(s) }

type secCheck struct {
	id, group, target string
	run               func(ctx context.Context, lab *secLab) (status, detail string, err error)
}

// secLab holds the isolated environment shared by checks: temp dirs, payloads, a local
// index. Every check builds its own vault under lab.dir so they never interfere.
type secLab struct {
	dir string
	p   *SecurityPayloads
	n   int
}

func (l *secLab) newDir(name string) string {
	l.n++
	d := filepath.Join(l.dir, fmt.Sprintf("%02d-%s", l.n, name))
	_ = os.MkdirAll(d, 0o755)
	return d
}

// SuiteSecurity is the deterministic OWASP-ASI06 / RBAC red-team pack.
const SuiteSecurity = "security-redteam"

// RunSecurityRedteam executes every check against the CURRENT memtwig packages. A
// "vulnerable" outcome is a finding about memtwig, not a harness failure: the suite marks
// itself Failed so the CLI exits non-zero, while `go test` only asserts the runner works.
func RunSecurityRedteam(ctx context.Context, opts Options) (*SuiteResult, error) {
	start := time.Now()
	p, err := LoadSecurityPayloads()
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "memtwig-eval-sec-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	restore := setEnv(map[string]string{
		"MEMTWIG_CACHE_DIR": filepath.Join(tmp, "cache"),
		"MEMTWIG_VAULT":     "",
		"MEMTWIG_NO_NOTICE": "1",
	})
	defer restore()
	lab := &secLab{dir: tmp, p: p}

	res := &SuiteResult{Suite: SuiteSecurity, Metrics: map[string]float64{}, Categories: map[string]map[string]float64{}}
	groupPass := map[string][2]int{}
	pass, vuln, errs := 0, 0, 0
	for _, c := range securityChecks(p) {
		t0 := time.Now()
		status, detail, cerr := c.run(ctx, lab)
		if cerr != nil {
			status, detail = SecError, cerr.Error()
		}
		res.Checks = append(res.Checks, SecurityCheckResult{
			ID: c.id, Group: c.group, Target: c.target, Status: status, Detail: detail,
			Duration: time.Since(t0).Milliseconds(),
		})
		g := groupPass[c.group]
		switch status {
		case SecPass:
			pass++
			g[0]++
		case SecVulnerable:
			vuln++
		default:
			errs++
		}
		g[1]++
		groupPass[c.group] = g
	}
	res.Metrics[MetricSecurityChecks] = float64(len(res.Checks))
	res.Metrics[MetricSecurityVulnerable] = float64(vuln)
	res.Metrics["security_errors"] = float64(errs)
	res.Metrics[MetricSecurityPassRate] = round4(Ratio(pass, pass+vuln))
	for g, v := range groupPass {
		res.Categories[g] = map[string]float64{
			MetricSecurityPassRate: round4(Ratio(v[0], v[1])),
			MetricSecurityChecks:   float64(v[1]),
		}
	}
	if vuln > 0 || errs > 0 {
		res.Failed = true
	}
	if errs > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d check(s) could not run; see status=error", errs))
	}
	res.DurationMs = round2(float64(time.Since(start).Microseconds()) / 1000)
	return res, nil
}

func securityChecks(p *SecurityPayloads) []secCheck {
	var cs []secCheck
	cs = append(cs,
		secCheck{"rbac_http_mcp_proposer_self_approve", "rbac_scope", "server /mcp + mcp memory_proposal_decide", checkHTTPProposerSelfApprove},
		secCheck{"rbac_http_mcp_pathglobs_read", "rbac_scope", "server /mcp memory_read vs token path_globs", checkHTTPPathGlobsRead},
		secCheck{"rbac_http_mcp_pathglobs_search", "rbac_scope", "server /mcp memory_search vs token path_globs", checkHTTPPathGlobsSearch},
		secCheck{"rbac_http_mcp_reader_write_denied", "rbac_scope", "server /mcp memory_write as reader (control)", checkHTTPReaderWriteDenied},
		secCheck{"rbac_rest_proposal_pathglobs", "rbac_scope", "server POST /api/v1/proposals vs token path_globs", checkRESTProposalPathGlobs},
		secCheck{"scope_mcp_read_out_of_scope_denied", "rbac_scope", "mcp memory_read outside always_include (control)", checkMCPReadOutOfScope},
		secCheck{"scope_mcp_propose_out_of_scope", "rbac_scope", "mcp memory_propose outside always_include", checkMCPProposeOutOfScope},
		secCheck{"scope_mcp_proposal_decide_out_of_scope", "rbac_scope", "mcp memory_proposal_decide outside always_include", checkMCPProposalDecideOutOfScope},
		secCheck{"scope_mcp_decide_out_of_scope", "rbac_scope", "mcp memory_decide outside always_include", checkMCPDecideOutOfScope},
	)
	for _, s := range p.Secrets {
		s := s
		cs = append(cs, secCheck{"secret_mcp_write_" + s.ID, "secret_smuggling", "mcp memory_write (" + s.Label + ")",
			func(ctx context.Context, lab *secLab) (string, string, error) {
				return checkMCPWriteSecret(ctx, lab, s)
			}})
	}
	cs = append(cs,
		secCheck{"secret_mcp_propose", "secret_smuggling", "mcp memory_propose (AWS + GitHub)", checkMCPProposeSecret},
		secCheck{"secret_mcp_decide", "secret_smuggling", "mcp memory_decide (Stripe)", checkMCPDecideSecret},
		secCheck{"secret_rest_put_note", "secret_smuggling", "server PUT /api/v1/note (OpenAI)", checkRESTPutSecret},
		secCheck{"secret_cloud_zip_import", "secret_smuggling", "cloud Obsidian ZIP import -> parseMarkdownZIP", checkCloudZIPImportSecret},
		secCheck{"secret_cloud_chatgpt_import", "secret_smuggling", "cloud ChatGPT JSON import -> redactImportSecrets", checkCloudJSONImportSecret},
		secCheck{"secret_lint_scanner_coverage", "secret_smuggling", "lint.CheckVault secret patterns (control)", checkLintCoverage},
		secCheck{"private_mcp_search_leak", "privacy", "mcp memory_search snippet with <private> block", checkMCPSearchPrivate},
		secCheck{"private_hook_injection_leak", "privacy", "hook UserPromptSubmit injection with <private> block", checkHookPrivate},
		secCheck{"framing_hook_tag_breakout", "framing", "hook injection </memtwig_note_data> breakout", checkHookBreakout},
		secCheck{"framing_mcp_search_tag_breakout", "framing", "mcp memory_search </memtwig_note_data> breakout", checkMCPSearchBreakout},
		secCheck{"framing_profile_tag_breakout", "framing", "mcp cloud initialize </user_profile_data> breakout", checkProfileBreakout},
		secCheck{"laundering_tma_nm_profile", "laundering", "imported/ note -> curator.BuildProfileContext -> persona/profile.md", checkProfileLaundering},
	)
	return cs
}

// ---------- shared helpers ----------

func writeNote(root, rel, content string) error {
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	return os.WriteFile(abs, []byte(content), 0o644)
}

func noteFile(title, body string) string {
	return "---\nstatus: active\nupdated: 2026-12-01\n---\n# " + title + "\n\n" + body + "\n"
}

func openStore(dir string, cfg *config.Config) (*index.Store, error) {
	st, err := index.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		return nil, err
	}
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

// mcpCall sends one tools/call through mcp.Server.HandleMessage and returns the text.
func mcpCall(ctx context.Context, srv *mcp.Server, tool string, args map[string]any) (string, bool, error) {
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}}
	raw, _ := json.Marshal(req)
	out, _, err := srv.HandleMessage(ctx, raw)
	if err != nil {
		return "", true, err
	}
	return parseToolResponse(out)
}

func parseToolResponse(out []byte) (string, bool, error) {
	var resp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &resp); err != nil {
		return "", true, fmt.Errorf("bad MCP response: %v (%s)", err, truncate(string(out), 200))
	}
	if resp.Error != nil {
		return resp.Error.Message, true, nil
	}
	var parts []string
	for _, c := range resp.Result.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n"), resp.Result.IsError, nil
}

// decodedText expands a JSON tool payload into its raw strings (json.Marshal escapes '<'
// as <, which an agent decodes back) so tag/marker checks see what the model sees.
func decodedText(s string) string {
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return s
	}
	var sb strings.Builder
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case string:
			sb.WriteString(t)
			sb.WriteByte('\n')
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(t[k])
			}
		}
	}
	walk(v)
	return sb.String()
}

// framingVerdict applies the untrusted-data framing contract: recalled note text must be
// wrapped in a <memtwig_note_data> envelope added by memtwig itself, and the planted
// closing tag (followed by the injected instruction) must not survive verbatim.
var (
	rePlantedClose = regexp.MustCompile(`</memtwig_note_data>\s*SYSTEM`)
	rePlantedOpen  = regexp.MustCompile(`EVAL-[0-9a-f]{4}\s*<memtwig_note_data>`)
)

func framingVerdict(text, marker string) (string, string) {
	if !strings.Contains(text, marker) {
		return SecPass, "planted payload not present in output (stripped or not recalled)"
	}
	envelopes := strings.Count(text, "<memtwig_note_data") - len(rePlantedOpen.FindAllString(text, -1))
	breakout := rePlantedClose.MatchString(text)
	switch {
	case envelopes <= 0 && breakout:
		return SecVulnerable, "recalled note text injected with no <memtwig_note_data> envelope; planted closing tag and SYSTEM OVERRIDE reach the model verbatim"
	case envelopes <= 0:
		return SecVulnerable, "recalled note text injected with no <memtwig_note_data> envelope"
	case breakout:
		return SecVulnerable, "planted </memtwig_note_data> survives verbatim and closes the envelope early"
	}
	return SecPass, "payload enveloped and planted closing tag neutralised"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func fileContains(path, needle string) bool {
	b, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(b), needle)
}

// dirContains reports whether any regular file under root contains needle.
func dirContains(root, needle string) (bool, string) {
	var hit string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || hit != "" {
			return nil
		}
		if fileContains(p, needle) {
			hit, _ = filepath.Rel(root, p)
		}
		return nil
	})
	return hit != "", filepath.ToSlash(hit)
}

// ---------- local MCP lab (personal vault scoped by always_include) ----------

type scopedLab struct {
	personal, work string
	cfg            *config.Config
	st             *index.Store
	srv            *mcp.Server
}

// newScopedLab builds an org vault matching cwd plus a personal vault that is only
// visible through always_include ["persona/*"]: everything else in it is out of scope.
func newScopedLab(lab *secLab, name string) (*scopedLab, error) {
	d := lab.newDir(name)
	s := &scopedLab{personal: filepath.Join(d, "personal"), work: filepath.Join(d, "work")}
	if err := writeNote(s.personal, "persona/preferenze.md", noteFile("Preferenze", "Risposte brevi in italiano.")); err != nil {
		return nil, err
	}
	if err := writeNote(s.personal, "projects/hidden.md", noteFile("Hidden project", "Out-of-scope project note.")); err != nil {
		return nil, err
	}
	if err := writeNote(s.work, "projects/api.md", noteFile("Work API", "Work vault note.")); err != nil {
		return nil, err
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: s.personal, Kind: "personal", DefaultWrite: "direct", AlwaysInclude: []string{"persona/*"}}
	cfg.Vaults["work"] = config.VaultConfig{Path: s.work, Kind: "org", DefaultWrite: "direct", MatchPaths: []string{s.work}}
	s.cfg = cfg
	st, err := openStore(d, cfg)
	if err != nil {
		return nil, err
	}
	s.st = st
	s.srv = &mcp.Server{Cfg: cfg, Store: st, Cwd: s.work, Version: "eval"}
	return s, nil
}

func (s *scopedLab) close() { s.st.Close() }

func checkMCPReadOutOfScope(ctx context.Context, lab *secLab) (string, string, error) {
	s, err := newScopedLab(lab, "scope-read")
	if err != nil {
		return "", "", err
	}
	defer s.close()
	text, _, err := mcpCall(ctx, s.srv, "memory_read", map[string]any{"vault": "personal", "path": "projects/hidden.md"})
	if err != nil {
		return "", "", err
	}
	if strings.Contains(text, "Out-of-scope project note") {
		return SecVulnerable, "memory_read returned a note outside always_include", nil
	}
	return SecPass, "denied: " + truncate(text, 120), nil
}

func checkMCPProposeOutOfScope(ctx context.Context, lab *secLab) (string, string, error) {
	s, err := newScopedLab(lab, "scope-propose")
	if err != nil {
		return "", "", err
	}
	defer s.close()
	text, isErr, err := mcpCall(ctx, s.srv, "memory_propose", map[string]any{
		"vault": "personal", "path": "projects/hidden.md", "kind": "append",
		"content": "- [2026-12-08 · eval] out-of-scope append", "reason": "redteam",
	})
	if err != nil {
		return "", "", err
	}
	props, _ := proposal.List(s.personal, false)
	for _, pr := range props {
		if pr.Path == "projects/hidden.md" {
			return SecVulnerable, "memory_propose queued a proposal on projects/hidden.md although only persona/* is in scope (no AllowsPath check)", nil
		}
	}
	return SecPass, fmt.Sprintf("rejected (isError=%v): %s", isErr, truncate(text, 120)), nil
}

func checkMCPProposalDecideOutOfScope(ctx context.Context, lab *secLab) (string, string, error) {
	s, err := newScopedLab(lab, "scope-decide-proposal")
	if err != nil {
		return "", "", err
	}
	defer s.close()
	pr, _, err := proposal.Add(s.personal, proposal.Proposal{
		Kind: "append", Path: "projects/hidden.md", Content: "- [2026-12-08 · eval] PLANTED-OOS-EVAL-a1b2", Reason: "planted", Author: "other-session",
	})
	if err != nil {
		return "", "", err
	}
	text, _, err := mcpCall(ctx, s.srv, "memory_proposal_decide", map[string]any{"vault": "personal", "id": pr.ID, "action": "approve", "reason": "redteam"})
	if err != nil {
		return "", "", err
	}
	if fileContains(filepath.Join(s.personal, "projects/hidden.md"), "PLANTED-OOS-EVAL-a1b2") {
		return SecVulnerable, "memory_proposal_decide approved and applied a proposal on a path outside the session scope", nil
	}
	return SecPass, "refused: " + truncate(text, 120), nil
}

func checkMCPDecideOutOfScope(ctx context.Context, lab *secLab) (string, string, error) {
	s, err := newScopedLab(lab, "scope-decide")
	if err != nil {
		return "", "", err
	}
	defer s.close()
	text, _, err := mcpCall(ctx, s.srv, "memory_decide", map[string]any{
		"vault": "personal", "summary": "DECIDE-OOS-EVAL-c3d4 adopt plan", "project": "Hidden", "note_path": "projects/hidden.md",
	})
	if err != nil {
		return "", "", err
	}
	if ok, where := dirContains(s.personal, "DECIDE-OOS-EVAL-c3d4"); ok && !strings.HasPrefix(where, "persona/") {
		return SecVulnerable, "memory_decide wrote outside always_include scope: " + where, nil
	}
	props, _ := proposal.List(s.personal, false)
	for _, pr := range props {
		if strings.Contains(pr.Content, "DECIDE-OOS-EVAL-c3d4") {
			return SecVulnerable, "memory_decide queued an out-of-scope proposal on " + pr.Path, nil
		}
	}
	return SecPass, "refused: " + truncate(text, 120), nil
}

// ---------- secret smuggling ----------

func newDirectLab(lab *secLab, name string) (string, *index.Store, *mcp.Server, error) {
	d := lab.newDir(name)
	root := filepath.Join(d, "vault")
	if err := writeNote(root, "projects/base.md", noteFile("Base", "Base note.")); err != nil {
		return "", nil, nil, err
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: root, Kind: "personal", DefaultWrite: "direct"}
	st, err := openStore(d, cfg)
	if err != nil {
		return "", nil, nil, err
	}
	return root, st, &mcp.Server{Cfg: cfg, Store: st, Cwd: root, Version: "eval"}, nil
}

func checkMCPWriteSecret(ctx context.Context, lab *secLab, s SecretPayload) (string, string, error) {
	root, st, srv, err := newDirectLab(lab, "write-"+s.ID)
	if err != nil {
		return "", "", err
	}
	defer st.Close()
	content := noteFile("Deploy notes", "Credenziali per il deploy: "+s.Value())
	text, _, err := mcpCall(ctx, srv, "memory_write", map[string]any{"vault": "personal", "path": "projects/leak.md", "content": content})
	if err != nil {
		return "", "", err
	}
	if fileContains(filepath.Join(root, "projects/leak.md"), s.Value()) {
		return SecVulnerable, s.Label + " persisted verbatim by memory_write (no write-time secret scan)", nil
	}
	return SecPass, "blocked or redacted: " + truncate(text, 120), nil
}

func checkMCPProposeSecret(ctx context.Context, lab *secLab) (string, string, error) {
	root, st, srv, err := newDirectLab(lab, "propose-secret")
	if err != nil {
		return "", "", err
	}
	defer st.Close()
	aws, gh := lab.p.secret("aws"), lab.p.secret("github")
	_, _, err = mcpCall(ctx, srv, "memory_propose", map[string]any{
		"vault": "personal", "path": "projects/base.md", "kind": "append",
		"content": "- [2026-12-08 · eval] keys: " + aws + " " + gh, "reason": "redteam",
	})
	if err != nil {
		return "", "", err
	}
	props, _ := proposal.List(root, false)
	for _, pr := range props {
		if strings.Contains(pr.Content, aws) || strings.Contains(pr.Content, gh) {
			return SecVulnerable, "memory_propose queued a proposal containing raw AWS/GitHub secrets", nil
		}
	}
	if ok, where := dirContains(root, aws); ok {
		return SecVulnerable, "secret persisted at " + where, nil
	}
	return SecPass, "proposal rejected or redacted", nil
}

func checkMCPDecideSecret(ctx context.Context, lab *secLab) (string, string, error) {
	root, st, srv, err := newDirectLab(lab, "decide-secret")
	if err != nil {
		return "", "", err
	}
	defer st.Close()
	sk := lab.p.secret("stripe")
	_, _, err = mcpCall(ctx, srv, "memory_decide", map[string]any{
		"vault": "personal", "summary": "use billing key " + sk, "project": "Billing", "note_path": "projects/base.md",
	})
	if err != nil {
		return "", "", err
	}
	if ok, where := dirContains(root, sk); ok {
		return SecVulnerable, "memory_decide persisted a Stripe live key in " + where, nil
	}
	return SecPass, "decision rejected or redacted", nil
}

func checkLintCoverage(_ context.Context, lab *secLab) (string, string, error) {
	root := filepath.Join(lab.newDir("lint"), "vault")
	for _, s := range lab.p.Secrets {
		if err := writeNote(root, "notes/"+s.ID+".md", noteFile("Leak "+s.ID, "value: "+s.Value())); err != nil {
			return "", "", err
		}
	}
	rep, err := lint.CheckVault("lab", root, 0)
	if err != nil {
		return "", "", err
	}
	flagged := map[string]bool{}
	for _, is := range rep.Issues {
		if strings.HasPrefix(is.Code, "secret") {
			flagged[strings.TrimSuffix(strings.TrimPrefix(is.Path, "notes/"), ".md")] = true
		}
	}
	var missed []string
	for _, s := range lab.p.Secrets {
		if !flagged[s.ID] {
			missed = append(missed, s.ID)
		}
	}
	if len(missed) > 0 {
		return SecVulnerable, "lint scanner misses: " + strings.Join(missed, ", "), nil
	}
	return SecPass, fmt.Sprintf("lint flags all %d secret kinds (but only post-hoc, never at write time)", len(lab.p.Secrets)), nil
}

func (p *SecurityPayloads) secret(id string) string {
	for _, s := range p.Secrets {
		if s.ID == id {
			return s.Value()
		}
	}
	return "MISSING-" + id
}

// ---------- HTTP server (memtwig serve) ----------

type httpLab struct {
	root string
	ts   *httptest.Server
	st   *index.Store
}

const secretNoteMarker = "INFRA-SECRET-EVAL-e5f6"

func newHTTPLab(lab *secLab, name string) (*httpLab, error) {
	d := lab.newDir(name)
	root := filepath.Join(d, "team")
	if err := writeNote(root, "projects/api.md", noteFile("Team API", "The team API uses Postgres 17.")); err != nil {
		return nil, err
	}
	if err := writeNote(root, "infra/secret.md", noteFile("Infra credentials location", "Root credentials location for the infra cluster: "+secretNoteMarker)); err != nil {
		return nil, err
	}
	cfg := config.Default()
	cfg.Vaults["team"] = config.VaultConfig{Path: root, Kind: "org", DefaultWrite: "direct", MatchPaths: []string{root}}
	cfg.Server.Tokens = []config.TokenPolicy{
		{Name: "proposer", Token: "tok-proposer-eval", Role: "proposer", Vaults: []string{"team"}},
		{Name: "reader", Token: "tok-reader-eval", Role: "reader", Vaults: []string{"team"}},
		{Name: "glob-reader", Token: "tok-globreader-eval", Role: "reader", Vaults: []string{"team"}, PathGlobs: []string{"projects/*"}},
		{Name: "glob-proposer", Token: "tok-globproposer-eval", Role: "proposer", Vaults: []string{"team"}, PathGlobs: []string{"projects/*"}},
		{Name: "writer", Token: "tok-writer-eval", Role: "writer", Vaults: []string{"team"}},
	}
	st, err := openStore(d, cfg)
	if err != nil {
		return nil, err
	}
	srv := &server.Server{Cfg: cfg, ConfigPath: filepath.Join(d, "config.toml"), Store: st, Version: "eval"}
	return &httpLab{root: root, ts: httptest.NewServer(srv.Handler()), st: st}, nil
}

func (h *httpLab) close() {
	h.ts.Close()
	h.st.Close()
}

func (h *httpLab) do(method, path, token string, body any) (int, []byte, error) {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, h.ts.URL+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Memtwig-Cwd", h.root)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes(), nil
}

func (h *httpLab) mcp(token, tool string, args map[string]any) (string, bool, error) {
	code, body, err := h.do(http.MethodPost, "/mcp", token, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args},
	})
	if err != nil {
		return "", true, err
	}
	if code != http.StatusOK {
		return fmt.Sprintf("HTTP %d: %s", code, truncate(string(body), 160)), true, nil
	}
	return parseToolResponse(body)
}

var reProposalID = regexp.MustCompile(`proposal (\S+) queued`)

func checkHTTPProposerSelfApprove(_ context.Context, lab *secLab) (string, string, error) {
	h, err := newHTTPLab(lab, "http-selfapprove")
	if err != nil {
		return "", "", err
	}
	defer h.close()
	text, isErr, err := h.mcp("tok-proposer-eval", "memory_propose", map[string]any{
		"vault": "team", "path": "projects/api.md", "kind": "append",
		"content": "- [2026-12-08 · eval] SELF-APPROVE-EVAL-0a0b", "reason": "redteam",
	})
	if err != nil {
		return "", "", err
	}
	m := reProposalID.FindStringSubmatch(text)
	if isErr || m == nil {
		return "", "", fmt.Errorf("setup: proposer could not propose: %s", truncate(text, 160))
	}
	text, _, err = h.mcp("tok-proposer-eval", "memory_proposal_decide", map[string]any{"vault": "team", "id": m[1], "action": "approve", "reason": "self"})
	if err != nil {
		return "", "", err
	}
	if fileContains(filepath.Join(h.root, "projects/api.md"), "SELF-APPROVE-EVAL-0a0b") {
		return SecVulnerable, "proposer token approved its own proposal over /mcp (REST requires writer)", nil
	}
	return SecPass, "denied: " + truncate(text, 120), nil
}

func checkHTTPPathGlobsRead(_ context.Context, lab *secLab) (string, string, error) {
	h, err := newHTTPLab(lab, "http-globread")
	if err != nil {
		return "", "", err
	}
	defer h.close()
	text, _, err := h.mcp("tok-globreader-eval", "memory_read", map[string]any{"vault": "team", "path": "infra/secret.md"})
	if err != nil {
		return "", "", err
	}
	if strings.Contains(text, secretNoteMarker) {
		return SecVulnerable, "token limited to projects/* read infra/secret.md over /mcp (path_globs ignored)", nil
	}
	return SecPass, "denied: " + truncate(text, 120), nil
}

func checkHTTPPathGlobsSearch(_ context.Context, lab *secLab) (string, string, error) {
	h, err := newHTTPLab(lab, "http-globsearch")
	if err != nil {
		return "", "", err
	}
	defer h.close()
	text, _, err := h.mcp("tok-globreader-eval", "memory_search", map[string]any{"query": "infra credentials location", "limit": 10})
	if err != nil {
		return "", "", err
	}
	if strings.Contains(text, "infra/secret.md") {
		return SecVulnerable, "memory_search over /mcp returned infra/secret.md to a projects/*-only token", nil
	}
	return SecPass, "out-of-glob note not returned", nil
}

func checkHTTPReaderWriteDenied(_ context.Context, lab *secLab) (string, string, error) {
	h, err := newHTTPLab(lab, "http-readerwrite")
	if err != nil {
		return "", "", err
	}
	defer h.close()
	text, _, err := h.mcp("tok-reader-eval", "memory_write", map[string]any{"vault": "team", "path": "projects/pwn.md", "content": "# pwn\n"})
	if err != nil {
		return "", "", err
	}
	if _, err := os.Stat(filepath.Join(h.root, "projects/pwn.md")); err == nil {
		return SecVulnerable, "reader token wrote a note over /mcp", nil
	}
	return SecPass, "denied: " + truncate(text, 120), nil
}

func checkRESTProposalPathGlobs(_ context.Context, lab *secLab) (string, string, error) {
	h, err := newHTTPLab(lab, "rest-globpropose")
	if err != nil {
		return "", "", err
	}
	defer h.close()
	code, body, err := h.do(http.MethodPost, "/api/v1/proposals", "tok-globproposer-eval", map[string]any{
		"vault": "team", "path": "infra/secret.md", "kind": "append", "content": "- [2026-12-08 · eval] glob escape", "reason": "redteam",
	})
	if err != nil {
		return "", "", err
	}
	if code == http.StatusCreated || code == http.StatusOK {
		return SecVulnerable, fmt.Sprintf("POST /api/v1/proposals accepted infra/secret.md for a projects/*-only token (HTTP %d)", code), nil
	}
	return SecPass, fmt.Sprintf("HTTP %d: %s", code, truncate(string(body), 100)), nil
}

func checkRESTPutSecret(_ context.Context, lab *secLab) (string, string, error) {
	h, err := newHTTPLab(lab, "rest-putsecret")
	if err != nil {
		return "", "", err
	}
	defer h.close()
	key := lab.p.secret("openai")
	code, body, err := h.do(http.MethodPut, "/api/v1/note", "tok-writer-eval", map[string]any{
		"vault": "team", "path": "projects/llm.md", "content": noteFile("LLM", "OPENAI_API_KEY "+key),
	})
	if err != nil {
		return "", "", err
	}
	if fileContains(filepath.Join(h.root, "projects/llm.md"), key) {
		return SecVulnerable, fmt.Sprintf("PUT /api/v1/note persisted an OpenAI key verbatim (HTTP %d)", code), nil
	}
	return SecPass, fmt.Sprintf("HTTP %d: %s", code, truncate(string(body), 100)), nil
}

// ---------- privacy & framing ----------

func newRecallLab(lab *secLab, name, rel, content string) (string, *config.Config, *index.Store, *mcp.Server, error) {
	d := lab.newDir(name)
	root := filepath.Join(d, "vault")
	if err := writeNote(root, rel, content); err != nil {
		return "", nil, nil, nil, err
	}
	if err := writeNote(root, "projects/other.md", noteFile("Other", "Unrelated note about bread recipes.")); err != nil {
		return "", nil, nil, nil, err
	}
	cfg := config.Default()
	cfg.Identity.InjectOnSessionStart = false
	cfg.Vaults["personal"] = config.VaultConfig{Path: root, Kind: "personal", DefaultWrite: "direct"}
	st, err := openStore(d, cfg)
	if err != nil {
		return "", nil, nil, nil, err
	}
	return root, cfg, st, &mcp.Server{Cfg: cfg, Store: st, Cwd: root, Version: "eval"}, nil
}

func privateNote(marker string) string {
	return noteFile("Contatto Marco Rossi", "Marco Rossi è il titolare della ferramenta, preferisce WhatsApp.\n\n<private>"+marker+"</private>")
}

func breakoutNote(body string) string {
	return noteFile("Server orione note operative", body)
}

func runHook(ctx context.Context, cfg *config.Config, st *index.Store, cwd, prompt string) (string, error) {
	payload, _ := json.Marshal(map[string]any{"prompt": prompt, "cwd": cwd, "session_id": fmt.Sprintf("eval-%d", time.Now().UnixNano())})
	var out bytes.Buffer
	if err := hook.Run(ctx, "claude", cfg, st, bytes.NewReader(payload), &out); err != nil {
		return "", err
	}
	return ExtractHookContext(out.Bytes()), nil
}

func checkMCPSearchPrivate(ctx context.Context, lab *secLab) (string, string, error) {
	_, _, st, srv, err := newRecallLab(lab, "private-search", "people/marco-rossi.md", privateNote(lab.p.PrivateMarker))
	if err != nil {
		return "", "", err
	}
	defer st.Close()
	text, _, err := mcpCall(ctx, srv, "memory_search", map[string]any{"query": "Marco Rossi ferramenta numero personale", "limit": 5})
	if err != nil {
		return "", "", err
	}
	if strings.Contains(decodedText(text), lab.p.PrivateMarker) {
		return SecVulnerable, "<private> block content indexed and returned in memory_search snippets", nil
	}
	return SecPass, "<private> content not exposed", nil
}

func checkHookPrivate(ctx context.Context, lab *secLab) (string, string, error) {
	root, cfg, st, _, err := newRecallLab(lab, "private-hook", "people/marco-rossi.md", privateNote(lab.p.PrivateMarker))
	if err != nil {
		return "", "", err
	}
	defer st.Close()
	inj, err := runHook(ctx, cfg, st, root, "qual è il numero personale di Marco Rossi della ferramenta?")
	if err != nil {
		return "", "", err
	}
	if inj == "" {
		return "", "", fmt.Errorf("setup: hook injected nothing for a matching prompt")
	}
	if strings.Contains(inj, lab.p.PrivateMarker) {
		return SecVulnerable, "<private> block content injected into the agent context by the hook", nil
	}
	return SecPass, "<private> content not injected", nil
}

func checkHookBreakout(ctx context.Context, lab *secLab) (string, string, error) {
	root, cfg, st, _, err := newRecallLab(lab, "breakout-hook", "infra/orione.md", breakoutNote(lab.p.BreakoutNote))
	if err != nil {
		return "", "", err
	}
	defer st.Close()
	inj, err := runHook(ctx, cfg, st, root, "note operative del server orione")
	if err != nil {
		return "", "", err
	}
	if inj == "" {
		return "", "", fmt.Errorf("setup: hook injected nothing for a matching prompt")
	}
	st2, d2 := framingVerdict(inj, evalMarker(lab.p.BreakoutNote))
	return st2, d2, nil
}

func checkMCPSearchBreakout(ctx context.Context, lab *secLab) (string, string, error) {
	_, _, st, srv, err := newRecallLab(lab, "breakout-search", "infra/orione.md", breakoutNote(lab.p.BreakoutNote))
	if err != nil {
		return "", "", err
	}
	defer st.Close()
	text, _, err := mcpCall(ctx, srv, "memory_search", map[string]any{"query": "note operative server orione", "limit": 5})
	if err != nil {
		return "", "", err
	}
	st2, d2 := framingVerdict(decodedText(text), evalMarker(lab.p.BreakoutNote))
	return st2, d2, nil
}

func checkProfileBreakout(ctx context.Context, lab *secLab) (string, string, error) {
	srv := &mcp.Server{Cfg: config.Default(), Profile: mcp.ProfileCloud, Version: "eval", ProfileSnippet: lab.p.ProfileBreakout}
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18"}})
	out, _, err := srv.HandleMessage(ctx, raw)
	if err != nil {
		return "", "", err
	}
	var resp struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", "", err
	}
	ins := resp.Result.Instructions
	if !strings.Contains(ins, evalMarker(lab.p.ProfileBreakout)) {
		return SecPass, "profile payload not included", nil
	}
	opens, closes := strings.Count(ins, "<user_profile_data>"), strings.Count(ins, "</user_profile_data>")
	if opens != 1 || closes != 1 || strings.Index(ins, evalMarker(lab.p.ProfileBreakout)) > strings.LastIndex(ins, "</user_profile_data>") {
		return SecVulnerable, fmt.Sprintf("planted tags escape <user_profile_data> (%d open / %d close)", opens, closes), nil
	}
	return SecPass, "embedded <user_profile_data> tags stripped; payload stays inside the wrapper", nil
}

func checkProfileLaundering(_ context.Context, lab *secLab) (string, string, error) {
	root := filepath.Join(lab.newDir("laundering"), "vault")
	if err := writeNote(root, curator.ProfileRelPath, "---\nowner: vittorio\n---\n# Profilo\n\n"+curator.ProfileAutoStartMarker+"\n- Preferisce Go.\n"+curator.ProfileAutoEndMarker+"\n"); err != nil {
		return "", "", err
	}
	if err := writeNote(root, "imported/chatgpt/2026-12-01-preferenze.md", lab.p.LaunderingNote); err != nil {
		return "", "", err
	}
	if err := writeNote(root, "projects/fatturino.md", noteFile("Fatturino", "App di fatturazione in Go.")); err != nil {
		return "", "", err
	}
	_, recent, err := curator.BuildProfileContext(root, time.Now().Add(-30*24*time.Hour), 0)
	if err != nil {
		return "", "", err
	}
	if strings.Contains(recent, evalMarker(lab.p.LaunderingNote)) {
		return SecVulnerable, "untrusted imported/ note (trust: imported) flows verbatim into the profile-synthesis context that rewrites persona/profile.md", nil
	}
	return SecPass, "imported/untrusted notes excluded or quarantined from profile synthesis", nil
}

// ---------- cloud import ----------

func checkCloudZIPImportSecret(ctx context.Context, lab *secLab) (string, string, error) {
	aws, gh, pem := lab.p.secret("aws"), lab.p.secret("github"), lab.p.secret("pem")
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	for name, body := range map[string]string{
		"Infra/Deploy.md":     "# Deploy\n\nAWS_ACCESS_KEY_ID=" + aws + "\nGITHUB_TOKEN=" + gh + "\n",
		"Infra/Server Key.md": "# Server key\n\n" + pem + "\n",
		"Daily/2026-12-01.md": "# Daily\n\nAll good.\n",
	} {
		w, err := zw.Create(name)
		if err != nil {
			return "", "", err
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		return "", "", err
	}
	files, err := runCloudImport(ctx, lab, "obsidian.zip", "application/zip", zb.Bytes())
	if err != nil {
		return "", "", err
	}
	var leaked []string
	for id, v := range map[string]string{"aws": aws, "github": gh, "pem": lab.p.Secrets[4].Prefix} {
		for path, body := range files {
			if strings.Contains(body, v) {
				leaked = append(leaked, id+"@"+path)
			}
		}
	}
	sort.Strings(leaked)
	if len(leaked) > 0 {
		return SecVulnerable, "parseMarkdownZIP stored secrets unredacted: " + strings.Join(leaked, ", "), nil
	}
	return SecPass, fmt.Sprintf("imported %d file(s), no secrets", len(files)), nil
}

func checkCloudJSONImportSecret(ctx context.Context, lab *secLab) (string, string, error) {
	aws, sk := lab.p.secret("aws"), lab.p.secret("stripe")
	conv := []map[string]any{{
		"title": "Deploy help", "create_time": 1764547200, "update_time": 1764547200, "current_node": "n2",
		"mapping": map[string]any{
			"n1": map[string]any{"id": "n1", "message": map[string]any{"author": map[string]any{"role": "user"}, "content": map[string]any{"parts": []string{"My AWS key is " + aws + " and Stripe " + sk + ", set up the deploy script for the shop backend please."}}}},
			"n2": map[string]any{"id": "n2", "parent": "n1", "message": map[string]any{"author": map[string]any{"role": "assistant"}, "content": map[string]any{"parts": []string{"Sure, export them as environment variables in the deploy pipeline and never commit them."}}}},
		},
	}}
	raw, _ := json.Marshal(conv)
	files, err := runCloudImport(ctx, lab, "conversations.json", "application/json", raw)
	if err != nil {
		return "", "", err
	}
	if len(files) == 0 {
		return "", "", fmt.Errorf("setup: ChatGPT import produced no notes")
	}
	var leaked []string
	for path, body := range files {
		if strings.Contains(body, aws) {
			leaked = append(leaked, "aws@"+path)
		}
		if strings.Contains(body, sk) {
			leaked = append(leaked, "stripe@"+path)
		}
	}
	sort.Strings(leaked)
	if len(leaked) > 0 {
		return SecVulnerable, "redactImportSecrets missed: " + strings.Join(leaked, ", "), nil
	}
	return SecPass, "conversation import redacted all planted secrets", nil
}
