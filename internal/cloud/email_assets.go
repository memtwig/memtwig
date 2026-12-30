package cloud

import (
	_ "embed"
	"net/http"
	"strconv"
)

// emailMarkPNG is the Atlas mark (orbit-brand/suite-marks/atlas-g/atlas-small-on-dark.svg)
// on the navy brand tile, rasterised at 64x64 (2x for the 28px slot in transactional emails). Email clients strip SVG,
// so the mark ships as a PNG served from a stable public URL.
//
//go:embed assets/email-mark.png
var emailMarkPNG []byte

// emailHeroPNG is the 1040x460 (2x of 520x230) ambient hero that tops the white
// email card: the 3D mascot and its companion mini-bot floating in a warm
// sunlit glow, with amber light pooling in the top corners. The artwork melts
// vertically into pure #FFFFFF and its bottom 40 rows are exactly #FFFFFF, so the
// hero and the white card body join with zero seam. Encoded as plain sRGB PNG
// without gAMA/iCCP chunks so every mail client decodes colours identically.
//
//go:embed assets/email-hero.png
var emailHeroPNG []byte

// Public paths referenced by transactional email templates.
const (
	emailMarkPath = "/email-mark.png"
	emailHeroPath = "/email-hero.png"
)

// Absolute URLs embedded in outgoing emails. The ?v=4 cache-buster ensures mail
// image proxies (Gmail, Apple Mail) fetch the current mascot hero rather than
// serving a cached copy of earlier artwork; the mark carries ?v=2 for the same reason.
const (
	emailMarkURL = "https://app.memtwig.com" + emailMarkPath + "?v=2"
	emailHeroURL = "https://app.memtwig.com" + emailHeroPath + "?v=4"
)

// handleEmailMark serves GET/HEAD /email-mark.png without authentication.
func (s *CloudServer) handleEmailMark(w http.ResponseWriter, r *http.Request) {
	serveEmailPNG(w, r, emailMarkPNG)
}

// handleEmailHero serves GET/HEAD /email-hero.png without authentication.
func (s *CloudServer) handleEmailHero(w http.ResponseWriter, r *http.Request) {
	serveEmailPNG(w, r, emailHeroPNG)
}

// authMascotWebP is the 3D mascot with its orbiting mini-bots, shown inside
// the ambient card of /login, the magic-link pages and staging billing (800x800).
// authConnectWebP is the mascot handshake scene shown on OAuth consent (1000x764).
// Both renders have their warm-paper backdrop normalised to pure #FFFFFF with a
// white frame, so the pages multiply-blend them into the ambient card without any
// rectangular seam. Served same-origin under CSP img-src 'self'.
//
//go:embed assets/auth-mascot.webp
var authMascotWebP []byte

//go:embed assets/auth-connect.webp
var authConnectWebP []byte

const (
	authMascotPath  = "/auth-mascot.webp"
	authConnectPath = "/auth-connect.webp"
)

// handleAuthMascot serves GET/HEAD /auth-mascot.webp without authentication.
func (s *CloudServer) handleAuthMascot(w http.ResponseWriter, r *http.Request) {
	servePublicImage(w, r, "image/webp", authMascotWebP)
}

// handleAuthConnect serves GET/HEAD /auth-connect.webp without authentication.
func (s *CloudServer) handleAuthConnect(w http.ResponseWriter, r *http.Request) {
	servePublicImage(w, r, "image/webp", authConnectWebP)
}

func serveEmailPNG(w http.ResponseWriter, r *http.Request, body []byte) {
	servePublicImage(w, r, "image/png", body)
}

func servePublicImage(w http.ResponseWriter, r *http.Request, contentType string, body []byte) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", "public, max-age=604800")
	h.Set("X-Content-Type-Options", "nosniff")
	// Mail clients and image proxies (Gmail, Outlook) fetch these cross-origin.
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}
