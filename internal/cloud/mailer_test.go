package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func captureResend(t *testing.T) (*ResendMailer, *map[string]any) {
	t.Helper()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = nil
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		_, _ = w.Write([]byte(`{"id":"email_123"}`))
	}))
	t.Cleanup(srv.Close)
	m, err := NewResendMailer(ResendMailerConfig{APIKey: "re_test_key", Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return m, &got
}

func TestResendMailerSendsHTMLAndText(t *testing.T) {
	minutes := strconv.Itoa(int(DefaultMagicLinkTTL / time.Minute))
	const link = "https://app.memtwig.com/api/v1/auth/magic-link/verify?token=abc&next=<x>\"y"

	cases := []struct {
		purpose, subject, heading, cta string
	}{
		{"login", "Sign in to Orbit Atlas", "Sign in to Orbit Atlas", "Sign in to Orbit Atlas"},
		{"", "Sign in to Orbit Atlas", "Sign in to Orbit Atlas", "Sign in to Orbit Atlas"},
		{"signup", "Confirm your email for Orbit Atlas", "Confirm your email", "Confirm email"},
	}
	for _, tc := range cases {
		t.Run("purpose="+tc.purpose, func(t *testing.T) {
			m, got := captureResend(t)
			if err := m.SendMagicLink(context.Background(), "u+<b>@example.com", link, tc.purpose); err != nil {
				t.Fatalf("SendMagicLink: %v", err)
			}
			body := *got
			if body["subject"] != tc.subject {
				t.Fatalf("subject = %v, want %q", body["subject"], tc.subject)
			}
			html, _ := body["html"].(string)
			text, _ := body["text"].(string)
			if strings.TrimSpace(html) == "" || strings.TrimSpace(text) == "" {
				t.Fatalf("html and text must both be non-empty: html=%d text=%d", len(html), len(text))
			}

			// HTML: heading, CTA (HTML + Outlook VML), brand lockup, white card topped by
			// the ambient mascot hero, expiry, preheader, escaped link and email.
			escapedHref := `href="https://app.memtwig.com/api/v1/auth/magic-link/verify?token=abc&amp;next=%3cx%3e%22y"`
			for _, want := range []string{
				">" + tc.heading + "</h1>",
				">" + tc.cta + "</a>",
				`<img src="` + emailMarkURL + `" width="28" height="28" alt="Orbit Atlas"`,
				">Orbit Atlas</td>",
				">Cloud</td>",
				// Crisp white rounded card on the warm-paper canvas.
				`<table class="mt-card" role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#ffffff"`,
				"border:1px solid #ebe5d9;border-radius:24px",
				// Hero: the ambient mascot PNG as a fluid <img> at the top of the card.
				`<img class="mt-hero-img" src="` + emailHeroURL + `" width="520" height="230" alt=""`,
				"max-width:520px;height:auto;border-radius:24px 24px 0 0",
				`xmlns:v="urn:schemas-microsoft-com:vml"`,
				`<body class="mt-canvas" bgcolor="#f6f3ec"`,
				// Outlook desktop: VML roundrect CTA with the same escaped link.
				"<!--[if mso]><v:roundrect ",
				escapedHref + ` style="height:50px;v-text-anchor:middle;width:280px;" arcsize="24%" stroke="f" fillcolor="#1b2636">`,
				">" + tc.cta + "</center></v:roundrect><![endif]-->",
				"<!--[if !mso]><!-->",
				"<!--<![endif]-->",
				`bgcolor="#1b2636"`,
				"This link expires in " + minutes + " minutes and works once.",
				"expires in " + minutes + " minutes", // preheader
				"Didn't request it? You can safely ignore this email.",
				`<meta name="color-scheme" content="light dark">`,
				"@media (prefers-color-scheme:dark)",
				"@media (max-width:600px)",
				"<!--[if mso]><table",
				escapedHref,
				"token=abc&amp;next=&lt;x&gt;&#34;y</a>",
				"u&#43;&lt;b&gt;@example.com",
				"display:none;max-height:0",
				`href="https://getorbit.dev/privacy"`,
			} {
				if !strings.Contains(html, want) {
					t.Errorf("html missing %q", want)
				}
			}
			// Calm card interior: no pills, eyebrow, boxed grey strips or meta strip.
			for _, bad := range []string{
				"border-radius:999px", "ONE-TIME SIGN-IN", "VERIFY EMAIL", "#e6e0d4",
				">single-use</td>", "box-shadow", "Nobody can use it",
			} {
				if strings.Contains(html, bad) {
					t.Errorf("calm card email must not contain %q", bad)
				}
			}
			if n := strings.Count(html, "border:1px solid"); n != 1 {
				t.Errorf("only the card may carry a border, found %d", n)
			}
			// Order: lockup, card, hero, heading, CTA, footnote, fallback link, then the
			// quiet footer outside the card.
			order := []string{emailMarkURL, `class="mt-card"`, emailHeroURL, "</h1>", "<!--[if mso]><v:roundrect", "This link expires in", "Button not working?", `href="https://getorbit.dev/privacy"`}
			for i := 1; i < len(order); i++ {
				if strings.Index(html, order[i-1]) > strings.Index(html, order[i]) {
					t.Errorf("%q must come before %q", order[i-1], order[i])
				}
			}
			if strings.Contains(html, "font-weight:700") || strings.Contains(html, "<b>") {
				t.Errorf("html must avoid heavy 700/<b> bold")
			}
			for _, bad := range []string{"<x>", `"y`, "<b>@", "<svg"} {
				if strings.Contains(html, bad) {
					t.Errorf("html contains unescaped/forbidden %q", bad)
				}
			}
			if strings.Contains(html, "ZgotmplZ") {
				t.Errorf("html/template rejected a value: %s", html)
			}

			// Text: raw link on its own line, expiry, heading, security note.
			for _, want := range []string{tc.heading, "u+<b>@example.com", tc.cta + ":\n" + link + "\n", "expires in " + minutes + " minutes and works once", "safely ignore this email", "Orbit Atlas · getorbit.dev/atlas"} {
				if !strings.Contains(text, want) {
					t.Errorf("text missing %q:\n%s", want, text)
				}
			}
		})
	}
}

func TestMagicLinkEmailRejectsUnsafeScheme(t *testing.T) {
	msg, err := renderMagicLinkEmail("u@example.com", "javascript:alert(1)", "login")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msg.HTML, `href="javascript:`) {
		t.Fatalf("unsafe scheme reached href")
	}
	if !strings.Contains(msg.HTML, "<!--[if mso]><v:roundrect") || !strings.Contains(msg.HTML, `href="#ZgotmplZ"`) {
		t.Fatalf("VML button must neutralise an unsafe scheme through html/template")
	}
}

func TestEmailAssetsServedPublicly(t *testing.T) {
	st := newTestStack(t, 0)
	pngMagic := []byte("\x89PNG\r\n\x1a\n")
	assets := []struct {
		path          string
		width, height int
	}{
		{emailMarkPath, 64, 64},
		{emailHeroPath, 1040, 460},
	}
	for _, a := range assets {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rec := httptest.NewRecorder()
			st.server.ServeHTTP(rec, httptest.NewRequest(method, a.path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s: status %d", method, a.path, rec.Code)
			}
			h := rec.Header()
			for k, want := range map[string]string{
				"Content-Type":                 "image/png",
				"Cache-Control":                "public, max-age=604800",
				"Cross-Origin-Resource-Policy": "cross-origin",
				"X-Content-Type-Options":       "nosniff",
			} {
				if got := h.Get(k); got != want {
					t.Fatalf("%s %s: %s = %q, want %q", method, a.path, k, got, want)
				}
			}
			if n, err := strconv.Atoi(h.Get("Content-Length")); err != nil || n == 0 {
				t.Fatalf("%s %s: content-length %q", method, a.path, h.Get("Content-Length"))
			}
			if method == http.MethodGet {
				body := rec.Body.Bytes()
				if !bytes.HasPrefix(body, pngMagic) {
					t.Fatalf("%s: body is not a PNG: % x", a.path, body[:min(8, len(body))])
				}
				img, err := png.Decode(bytes.NewReader(body))
				if err != nil {
					t.Fatalf("%s: decode: %v", a.path, err)
				}
				if b := img.Bounds(); b.Dx() != a.width || b.Dy() != a.height {
					t.Fatalf("%s: expected %dx%d PNG, got %v", a.path, a.width, a.height, b)
				}
				if a.path == emailHeroPath {
					checkEmailHero(t, img, len(body))
				}
			} else if rec.Body.Len() != 0 {
				t.Fatalf("HEAD %s returned a body", a.path)
			}
		}
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, a.path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s: status %d", a.path, rec.Code)
		}
	}
}

// checkEmailHero verifies the ambient mascot hero that tops the white email card.
func checkEmailHero(t *testing.T, img image.Image, size int) {
	t.Helper()
	b := img.Bounds()
	rgb := func(x, y int) (uint32, uint32, uint32) {
		r, g, bl, _ := img.At(x, y).RGBA()
		return r >> 8, g >> 8, bl >> 8
	}
	// Bottom rows are exactly #ffffff so the hero melts into the white card body.
	for y := b.Dy() - 32; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			if r, g, bl := rgb(x, y); r != 0xff || g != 0xff || bl != 0xff {
				t.Fatalf("hero bottom pixel at (%d,%d) is #%02x%02x%02x, want #ffffff", x, y, r, g, bl)
			}
		}
	}
	// Warm sunlit top corners: amber-leaning paper (r > g > b, clearly not white).
	for _, p := range [][2]int{{6, 6}, {b.Dx() - 7, 6}} {
		r, g, bl := rgb(p[0], p[1])
		if !(r > g && g > bl && r-bl >= 40) {
			t.Fatalf("hero top corner (%d,%d) is #%02x%02x%02x, want a warm sunlit tone", p[0], p[1], r, g, bl)
		}
	}
	// The real 3D mascot sits in the middle: amber body and glowing eyes plus the
	// dark navy visor of the mascot and its mini-bot.
	var amber, navy int
	for y := 0; y < b.Dy()*3/4; y += 3 {
		for x := b.Dx()/2 - 200; x < b.Dx()/2+200; x += 3 {
			r, g, bl := rgb(x, y)
			if r > g && g > bl && r-bl > 60 {
				amber++
			}
			if r < 70 && g < 80 && bl < 110 && bl >= r {
				navy++
			}
		}
	}
	if amber < 400 || navy < 200 {
		t.Fatalf("hero must carry the amber mascot and its navy visor: amber=%d navy=%d", amber, navy)
	}
	// Zero green-dominant pixels anywhere in the hero artwork.
	for y := 0; y < b.Dy(); y += 5 {
		for x := 0; x < b.Dx(); x += 5 {
			if r, g, bl := rgb(x, y); g > r && g > bl {
				t.Fatalf("hero has green-dominant pixel at (%d,%d) #%02x%02x%02x", x, y, r, g, bl)
			}
		}
	}
	if size > 180*1024 {
		t.Fatalf("hero PNG is %d bytes, keep it under 180 KB", size)
	}
}

func TestAuthMascotAssetsServedPublicly(t *testing.T) {
	st := newTestStack(t, 0)
	for _, path := range []string{authMascotPath, authConnectPath} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rec := httptest.NewRecorder()
			st.server.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s: status %d", method, path, rec.Code)
			}
			h := rec.Header()
			for k, want := range map[string]string{
				"Content-Type":           "image/webp",
				"Cache-Control":          "public, max-age=604800",
				"X-Content-Type-Options": "nosniff",
			} {
				if got := h.Get(k); got != want {
					t.Fatalf("%s %s: %s = %q, want %q", method, path, k, got, want)
				}
			}
			n, err := strconv.Atoi(h.Get("Content-Length"))
			if err != nil || n == 0 || n > 120*1024 {
				t.Fatalf("%s %s: content-length %q (keep renders under 120 KB)", method, path, h.Get("Content-Length"))
			}
			body := rec.Body.Bytes()
			if method == http.MethodGet {
				if len(body) < 12 || string(body[:4]) != "RIFF" || string(body[8:12]) != "WEBP" {
					t.Fatalf("%s: body is not a WebP", path)
				}
			} else if len(body) != 0 {
				t.Fatalf("HEAD %s returned a body", path)
			}
		}
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s: status %d", path, rec.Code)
		}
	}
}

// TestWriteMagicLinkEmailPreview writes rendered emails for visual review when
// MEMTWIG_EMAIL_PREVIEW_DIR is set; it is a no-op in normal runs.
func TestWriteMagicLinkEmailPreview(t *testing.T) {
	dir := os.Getenv("MEMTWIG_EMAIL_PREVIEW_DIR")
	if dir == "" {
		t.Skip("set MEMTWIG_EMAIL_PREVIEW_DIR to write previews")
	}
	for _, p := range []string{"login", "signup"} {
		msg, err := renderMagicLinkEmail("vitto@example.com", "https://app.memtwig.com/api/v1/auth/magic-link/verify?token=mt_ml_9f3c2a7b1e5d4c8a0b6f2e1d7c9a3b5e8f0a2c4d6e", p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p+".html"), []byte(msg.HTML), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p+".txt"), []byte(msg.Text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
