package cloud

import (
	"bytes"
	"context"
	"encoding/json"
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
		purpose, subject, heading, cta, eyebrow string
	}{
		{"login", "Sign in to Memtwig Cloud", "Sign in to Memtwig Cloud", "Sign in to Memtwig Cloud", "ONE-TIME SIGN-IN"},
		{"", "Sign in to Memtwig Cloud", "Sign in to Memtwig Cloud", "Sign in to Memtwig Cloud", "ONE-TIME SIGN-IN"},
		{"signup", "Confirm your email for Memtwig Cloud", "Confirm your email", "Confirm email", "VERIFY EMAIL"},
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

			// HTML: heading, CTA, eyebrow, brand mark, expiry, preheader, escaped link and email.
			for _, want := range []string{
				">" + tc.heading + "</h1>",
				">" + tc.cta + "</a>",
				">" + tc.eyebrow + "</td>",
				`<img src="` + emailMarkURL + `" width="32" height="32" alt="Memtwig"`,
				// Hero: Dawn Horizon gradient PNG as the cell background (HTML attr, inline CSS, Outlook VML).
				`background="` + emailHeroURL + `"`,
				"background-image:url('" + emailHeroURL + "')",
				"background-size:cover;background-position:center top;background-repeat:no-repeat",
				`<v:fill type="frame" src="` + emailHeroURL + `" color="#1b2636" />`,
				"<!--[if gte mso 9]></v:textbox></v:rect><![endif]-->",
				`xmlns:v="urn:schemas-microsoft-com:vml"`,
				`bgcolor="#1b2636"`, // hero fallback when images are blocked
				">Memtwig Cloud</td>",
				"border:1px solid rgba(232, 169, 98, 0.28)", // eyebrow pill
				"expires&nbsp;" + minutes + "m</td>",
				">single-use</td>",
				"expires in " + minutes + " minutes", // preheader
				"Didn't request this? You can safely ignore this email.</p>",
				`<meta name="color-scheme" content="dark">`,
				`bgcolor="#0e1116"`,
				`bgcolor="#14171d"`,
				"border:1px solid #232b36",
				"linear-gradient(180deg,#e09a55 0%,#cf8238 100%)",
				"@media (max-width:600px)",
				"<!--[if mso]>",
				`href="https://app.memtwig.com/api/v1/auth/magic-link/verify?token=abc&amp;next=%3cx%3e%22y"`,
				"token=abc&amp;next=&lt;x&gt;&#34;y</a>",
				"u&#43;&lt;b&gt;@example.com",
				"display:none;max-height:0",
			} {
				if !strings.Contains(html, want) {
					t.Errorf("html missing %q", want)
				}
			}
			if strings.Contains(html, "Nobody can use it") {
				t.Errorf("html still carries the dropped second security sentence")
			}
			// No divider between the hero artwork and the card body: the PNG fades into it.
			if i := strings.Index(html, `class="mt-hero"`); i < 0 || strings.Contains(html[i:i+strings.Index(html[i:], "</h1>")], "border-bottom") {
				t.Errorf("hero must melt into the card body without a border")
			}
			// The lockup lives inside the hero cell, on top of the glow (not below it).
			heroAt, bodyAt := strings.Index(html, `class="mt-hero"`), strings.Index(html, `class="mt-body"`)
			for _, inHero := range []string{emailMarkURL, ">Memtwig Cloud</td>", ">" + tc.eyebrow + "</td>"} {
				if j := strings.Index(html, inHero); j < heroAt || j > bodyAt {
					t.Errorf("%q must sit inside the hero cell", inHero)
				}
			}
			if strings.Contains(html, "<img src=\""+emailHeroURL) {
				t.Errorf("hero PNG must be a cell background, not an <img>")
			}
			if strings.Contains(html, "font-weight:700") || strings.Contains(html, "font-weight:600") || strings.Contains(html, "<b>") {
				t.Errorf("html must stay at weight 500 (no bold)")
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
			for _, want := range []string{tc.heading, "\n" + link + "\n", "expires in " + minutes + " minutes", "safely ignore this email", "memtwig cloud · app.memtwig.com · memtwig.com"} {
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
}

func TestEmailAssetsServedPublicly(t *testing.T) {
	st := newTestStack(t, 0)
	pngMagic := []byte("\x89PNG\r\n\x1a\n")
	assets := []struct {
		path          string
		width, height int
	}{
		{emailMarkPath, 64, 64},
		{emailHeroPath, 1040, 380},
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
					// Bottom 4 rows are the thin #d68c45 dawn horizon line.
					b := img.Bounds()
					for y := b.Dy() - 4; y < b.Dy(); y++ {
						for x := 0; x < b.Dx(); x++ {
							r, g, bl, _ := img.At(x, y).RGBA()
							if r>>8 != 0xd6 || g>>8 != 0x8c || bl>>8 != 0x45 {
								t.Fatalf("hero pixel at (%d,%d) is #%02x%02x%02x, want #d68c45", x, y, r>>8, g>>8, bl>>8)
							}
						}
					}
					// Just above the line the gradient reaches the warm #443a32 bottom edge: r > g > b.
					r, g, bl, _ := img.At(b.Dx()/2, b.Dy()-5).RGBA()
					if !(r>>8 > g>>8 && g>>8 > bl>>8) {
						t.Fatalf("hero bottom edge missing warm tint: pixel is #%02x%02x%02x", r>>8, g>>8, bl>>8)
					}
					// The dusk gradient must be there and green must never dominate:
					// the upper area is dusk blue (b > g > r), zero green tint anywhere.
					r, g, bl, _ = img.At(b.Dx()/2, b.Dy()/4).RGBA()
					if bl>>8 <= g>>8 || g>>8 <= r>>8 {
						t.Fatalf("hero dusk gradient missing: upper pixel is #%02x%02x%02x", r>>8, g>>8, bl>>8)
					}
					for y := 0; y < b.Dy()-4; y += 17 {
						for x := 0; x < b.Dx(); x += 17 {
							r, g, bl, _ := img.At(x, y).RGBA()
							if g > r && g > bl {
								t.Fatalf("hero has green-dominant pixel at (%d,%d) #%02x%02x%02x", x, y, r>>8, g>>8, bl>>8)
							}
						}
					}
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
