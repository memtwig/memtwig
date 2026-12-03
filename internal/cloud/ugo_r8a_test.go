package cloud

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })
	return &buf
}

// R8a (Ugo re-review-5): over the per-network signup quota the JSON response is
// byte-identical to a real "sent" and carries the retry hint; the suppression is
// logged at [cloud-alert] level with a window counter.
func TestRegression_UgoR8a_SuppressedSignupSameResponseAndAlert(t *testing.T) {
	st := newTestStack(t, 100)
	logs := captureLog(t)
	const ip = "198.51.100.7"

	var okBody string
	for i := 0; i < DefaultMaxSignupsPerNetPerHour; i++ {
		before := len(st.mailer.links)
		rec := magicLinkReq(t, st, ip, fmt.Sprintf("ok%d@example.com", i))
		if rec.Code != http.StatusOK || len(st.mailer.links) != before+1 {
			t.Fatalf("signup %d within quota: %d, mails +%d", i, rec.Code, len(st.mailer.links)-before)
		}
		okBody = rec.Body.String()
	}
	if !strings.Contains(okBody, `"status":"sent"`) || !strings.Contains(okBody, MagicLinkSentMessage) {
		t.Fatalf("sent response lacks retry hint: %s", okBody)
	}
	if strings.Contains(logs.String(), "[cloud-alert]") {
		t.Fatalf("alert logged before any suppression: %s", logs.String())
	}

	// Past the 15-minute per-IP request limit (which answers 429), still inside the
	// hourly signup window: this is the silent-drop case R8a is about.
	st.now = st.now.Add(16 * time.Minute)
	before := len(st.mailer.links)
	rec := magicLinkReq(t, st, ip, "real-person@example.com")
	if len(st.mailer.links) != before {
		t.Fatal("over quota: mail must be suppressed")
	}
	if rec.Code != http.StatusOK || rec.Body.String() != okBody {
		t.Fatalf("over quota response differs from sent:\n got %d %q\nwant 200 %q", rec.Code, rec.Body.String(), okBody)
	}
	out := logs.String()
	if !strings.Contains(out, "[cloud-alert] signup_mail_suppressed count=1 ") ||
		!strings.Contains(out, "reason=net_quota net=198.51.100.0/24") || strings.Contains(out, ip) {
		t.Fatalf("missing [cloud-alert] suppression event: %s", out)
	}
	if strings.Contains(out, "real-person@example.com") {
		t.Fatal("alert log must not contain the email")
	}
}

func TestR8aSentResponsesMatch(t *testing.T) {
	for _, form := range []bool{false, true} {
		for _, redirect := range []string{"", "/oauth/authorize?client_id=cli_x"} {
			t.Run(fmt.Sprintf("form=%t/redirect=%t", form, redirect != ""), func(t *testing.T) {
				st := newTestStack(t, 100)
				logs := captureLog(t)
				if _, _, err := st.store.CreateUserWithTenant(context.Background(), "login@example.com", "", 100, st.now); err != nil {
					t.Fatal(err)
				}
				post := func(ip, email string) *httptest.ResponseRecorder {
					var body string
					contentType := "application/json"
					if form {
						body = url.Values{"email": {email}, "redirect": {redirect}}.Encode()
						contentType = "application/x-www-form-urlencoded"
					} else {
						body = fmt.Sprintf(`{"email":%q,"redirect":%q}`, email, redirect)
					}
					req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(body))
					req.RemoteAddr = ip + ":4000"
					req.Header.Set("Content-Type", contentType)
					req.Header.Set("Origin", "https://mcp.memtwig.com")
					rec := httptest.NewRecorder()
					st.server.ServeHTTP(rec, req)
					return rec
				}
				ok := post("198.51.100.7", "ok@example.com")
				for i := 1; i < DefaultMaxSignupsPerNetPerHour; i++ {
					post("198.51.100.7", fmt.Sprintf("n%d@example.com", i))
				}
				st.now = st.now.Add(16 * time.Minute)
				netQuota := post("198.51.100.7", "limited@example.com")
				for i := 0; i < DefaultMaxSignupsPerHour-DefaultMaxSignupsPerNetPerHour; i++ {
					post(fmt.Sprintf("203.0.113.%d", i+1), fmt.Sprintf("g%d@example.com", i))
				}
				globalCap := post("203.0.113.100", "global@example.com")
				if len(st.mailer.links) != DefaultMaxSignupsPerHour || !strings.Contains(logs.String(), "reason=net_quota") || !strings.Contains(logs.String(), "reason=global_cap") {
					t.Fatalf("quota paths not exercised: mails=%d logs=%s", len(st.mailer.links), logs.String())
				}
				login := post("203.0.113.101", "login@example.com")
				if len(st.mailer.links) != DefaultMaxSignupsPerHour+1 {
					t.Fatal("login did not send mail")
				}
				if !strings.Contains(ok.Body.String(), "If the email does not arrive within a few minutes, try again in an hour.") {
					t.Fatalf("missing retry text: %s", ok.Body.String())
				}
				for name, got := range map[string]*httptest.ResponseRecorder{"net_quota": netQuota, "global_cap": globalCap, "login": login} {
					if got.Code != ok.Code || got.Body.String() != ok.Body.String() || !reflect.DeepEqual(got.Result().Header, ok.Result().Header) {
						t.Errorf("%s differs: status=%d headers=%v body=%q; want status=%d headers=%v body=%q", name, got.Code, got.Result().Header, got.Body.String(), ok.Code, ok.Result().Header, ok.Body.String())
					}
				}
			})
		}
	}
}

func TestR8aSignupLogMasksIPv6(t *testing.T) {
	st := newTestStack(t, 100)
	logs := captureLog(t)
	for i := 0; i <= DefaultMaxSignupsPerNetPerHour; i++ {
		if i == DefaultMaxSignupsPerNetPerHour {
			st.now = st.now.Add(16 * time.Minute)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(fmt.Sprintf(`{"email":"v6%d@example.com"}`, i)))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "[2001:db8:abcd:1234::42]:4000"
		st.server.ServeHTTP(httptest.NewRecorder(), req)
	}
	out := logs.String()
	if !strings.Contains(out, "reason=net_quota net=2001:db8:abcd::/48") || !strings.Contains(out, "[cloud-ratelimit] signup mail suppressed net=2001:db8:abcd::/48") || strings.Contains(out, "1234") || strings.Contains(out, "@example.com") {
		t.Fatalf("unmasked signup log: %s", out)
	}
}

// R8a: the HTML form shows the same retry hint on sent and suppressed signups.
func TestRegression_UgoR8a_FormSentPageUniform(t *testing.T) {
	st := newTestStack(t, 100)
	captureLog(t)
	post := func(email string) (int, string) {
		form := url.Values{"email": {email}}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://mcp.memtwig.com")
		req.RemoteAddr = "198.51.100.9:4000"
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	var okPage string
	for i := 0; i < DefaultMaxSignupsPerNetPerHour; i++ {
		_, okPage = post(fmt.Sprintf("f%d@example.com", i))
	}
	if !strings.Contains(okPage, "Check your email") || !strings.Contains(okPage, MagicLinkSentMessage) {
		t.Fatalf("sent page lacks retry hint: %s", okPage)
	}
	st.now = st.now.Add(16 * time.Minute)
	code, page := post("late@example.com")
	if code != http.StatusOK || page != okPage {
		t.Fatalf("suppressed page differs from sent page: %d\n%s", code, page)
	}
}

// R8a: login links for registered users carry the same hint (uniform on every "sent").
func TestRegression_UgoR8a_LoginSentSameText(t *testing.T) {
	st := newTestStack(t, 100)
	if _, _, err := st.store.CreateUserWithTenant(context.Background(), "vero@example.com", "", 100, st.now); err != nil {
		t.Fatal(err)
	}
	login := magicLinkReq(t, st, "203.0.113.20", "vero@example.com").Body.String()
	signup := magicLinkReq(t, st, "203.0.113.21", "nuovo@example.com").Body.String()
	if login != signup || !strings.Contains(login, MagicLinkSentMessage) {
		t.Fatalf("login and signup sent responses differ: %q vs %q", login, signup)
	}
}

// R8a: two people in the same IPv4 /24 but on different addresses no longer share a
// signup quota; IPv6 stays per /48.
func TestRegression_UgoR8a_SameSlash24DifferentAddressNotBlocked(t *testing.T) {
	st := newTestStack(t, 100)
	logs := captureLog(t)
	for i := 0; i < DefaultMaxSignupsPerNetPerHour; i++ {
		magicLinkReq(t, st, "198.51.100.10", fmt.Sprintf("flood%d@example.com", i))
	}
	st.now = st.now.Add(16 * time.Minute)
	magicLinkReq(t, st, "198.51.100.10", "flood-late@example.com")
	if !strings.Contains(logs.String(), "[cloud-alert]") {
		t.Fatal("expected the first address to be over quota")
	}
	before := len(st.mailer.links)
	magicLinkReq(t, st, "198.51.100.11", "neighbour@example.com")
	if len(st.mailer.links) != before+1 {
		t.Fatal("same /24, different /32: signup mail must be sent")
	}

	for i := 0; i < DefaultMaxSignupsPerNetPerHour; i++ {
		magicLinkReq(t, st, fmt.Sprintf("2001:db8:5:%x::1", i+1), fmt.Sprintf("v6-%d@example.com", i))
	}
	before = len(st.mailer.links)
	magicLinkReq(t, st, "2001:db8:5:ff::1", "v6-late@example.com")
	if len(st.mailer.links) != before {
		t.Fatal("IPv6 quota must stay per /48")
	}
}

func TestSignupNetworkKey(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7": "203.0.113.7", "::ffff:203.0.113.7": "203.0.113.7",
		"2001:db8:1:2::/64": "2001:db8:1::/48", "2001:db8:1:2::5": "2001:db8:1::/48", "garbage": "garbage",
	} {
		if got := SignupNetworkKey(in); got != want {
			t.Fatalf("SignupNetworkKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAlertCounterMilestones(t *testing.T) {
	logs := captureLog(t)
	st := newTestStack(t, 1)
	c := NewAlertCounter("x", 0, func() time.Time { return st.now })
	for i := 0; i < 120; i++ {
		c.Hit("d")
	}
	if got := strings.Count(logs.String(), "[cloud-alert] x "); got != 3 { // 1, 10, 100
		t.Fatalf("alert lines: %d, want 3\n%s", got, logs.String())
	}
	st.now = st.now.Add(2 * time.Hour)
	if n := c.Hit("d"); n != 1 {
		t.Fatalf("window must reset, count=%d", n)
	}
}
