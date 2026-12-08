package cloud

import (
	_ "embed"
	"net/http"
	"strconv"
)

// emailMarkPNG is the Memtwig twig mark rasterised from site/public/favicon.svg at
// 64x64 (2x for the 28px slot in transactional emails). Email clients strip SVG,
// so the mark ships as a PNG served from a stable public URL.
//
//go:embed assets/email-mark.png
var emailMarkPNG []byte

// emailHeroPNG is the 1040x380 (2x of 520x190) backdrop of the hero cell at the
// top of transactional emails: a still of the emerald lava-lamp glow from
// .onboarding-glow-panel (forest-obsidian base, mint/jade orbs, film grain). The
// brand lockup is live HTML placed on top of it. Its bottom 40 rows are exactly
// #0a0e0c (the email card colour), so the glow melts into the card body with no
// seam. Indexed PNG without gAMA/iCCP chunks, so every client decodes it as sRGB.
//
//go:embed assets/email-hero.png
var emailHeroPNG []byte

// Public paths referenced by transactional email templates.
const (
	emailMarkPath = "/email-mark.png"
	emailHeroPath = "/email-hero.png"
)

// Absolute URLs embedded in outgoing emails.
const (
	emailMarkURL = "https://app.memtwig.com" + emailMarkPath
	emailHeroURL = "https://app.memtwig.com" + emailHeroPath
)

// handleEmailMark serves GET/HEAD /email-mark.png without authentication.
func (s *CloudServer) handleEmailMark(w http.ResponseWriter, r *http.Request) {
	serveEmailPNG(w, r, emailMarkPNG)
}

// handleEmailHero serves GET/HEAD /email-hero.png without authentication.
func (s *CloudServer) handleEmailHero(w http.ResponseWriter, r *http.Request) {
	serveEmailPNG(w, r, emailHeroPNG)
}

func serveEmailPNG(w http.ResponseWriter, r *http.Request, body []byte) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", "public, max-age=604800")
	h.Set("X-Content-Type-Options", "nosniff")
	// Mail clients and image proxies (Gmail, Outlook) fetch this cross-origin.
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}
