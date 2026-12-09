package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/memtwig/memtwig/internal/cloud"
	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/vecindex"
)

var version = "cloud-dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		store, err := cloud.NewPGStore(ctx, dbURL)
		if err != nil {
			log.Fatalf("init postgres store: %v", err)
		}
		defer store.Close()
		if err := store.RunMigrations(ctx); err != nil {
			log.Fatalf("run migrations: %v", err)
		}
		log.Printf("memtwig-cloud %s: migrations applied successfully", version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "invite" {
		runInviteCLI(ctx, dbURL, os.Args[2:])
		return
	}

	addr := envOr("MEMTWIG_CLOUD_ADDR", ":8080")
	dataRoot := envOr("MEMTWIG_CLOUD_DATA_ROOT", "/data/tenants")
	maxTenants := envInt("MEMTWIG_CLOUD_MAX_TENANTS", cloud.DefaultMaxTenants)
	maxTenantBytes := envInt64("MEMTWIG_CLOUD_MAX_TENANT_BYTES", cloud.DefaultMaxTenantBytes)
	maxImportBytes := envInt64("MEMTWIG_CLOUD_MAX_IMPORT_BYTES", cloud.DefaultMaxImportBytes)
	workerCount := envInt("MEMTWIG_CLOUD_WORKERS", 2)

	issuer := envOr("MEMTWIG_CLOUD_ISSUER", "https://app.memtwig.com")
	resourceURL := envOr("MEMTWIG_CLOUD_RESOURCE_URL", strings.TrimRight(issuer, "/")+"/mcp")
	// Single-host default: serve login + OAuth consent on the same host so __Host- cookies work without cross-subdomain Domain sharing.
	appURL := envOr("MEMTWIG_CLOUD_APP_URL", issuer)
	rpID := envOr("MEMTWIG_CLOUD_RP_ID", "memtwig.com")
	rpOrigins := splitCSV(envOr("MEMTWIG_CLOUD_RP_ORIGINS", appURL))
	redirectFromHosts := splitCSV(os.Getenv("MEMTWIG_CLOUD_REDIRECT_FROM_HOSTS"))
	allowedRedirectHosts := splitCSV(os.Getenv("MEMTWIG_CLOUD_ALLOWED_REDIRECT_HOSTS"))
	// Hostnames accepted in the Origin header of /mcp requests (empty = built-in default list).
	allowedMCPOriginHosts := splitCSV(os.Getenv("MEMTWIG_CLOUD_ALLOWED_MCP_ORIGIN_HOSTS"))
	secureCookie := envBool("MEMTWIG_CLOUD_SECURE_COOKIE", true)

	if err := validateAuthHostCoherence(issuer, appURL); err != nil {
		log.Fatalf("invalid host configuration: %v", err)
	}

	stubMailerMode := strings.TrimSpace(os.Getenv("MEMTWIG_CLOUD_STUB_MAILER"))
	devLogMailer := envBool("MEMTWIG_CLOUD_DEV_LOG_MAILER", false)
	billingStub := envBool("MEMTWIG_CLOUD_BILLING_STUB", false)
	embedProvider := envOr("MEMTWIG_CLOUD_EMBED_PROVIDER", "none")

	stubFlags := cloud.StubFlags{
		StubMailer:    stubMailerMode,
		DevLogMailer:  devLogMailer,
		BillingStub:   billingStub,
		EmbedProvider: embedProvider,
	}
	if err := cloud.ValidateStubHosts(stubFlags, issuer, appURL, rpOrigins); err != nil {
		log.Fatalf("stub guard failed: %v", err)
	}
	if active := stubFlags.Active(); len(active) > 0 {
		log.Printf("memtwig-cloud %s: STAGING STUBS ACTIVE (%s)", version, strings.Join(active, ", "))
	}

	mailer, err := buildMailerFromEnv()
	if err != nil {
		log.Fatalf("init mailer: %v", err)
	}

	store, err := cloud.NewPGStore(ctx, dbURL)
	if err != nil {
		log.Fatalf("init postgres store: %v", err)
	}
	defer store.Close()

	if envBool("MEMTWIG_CLOUD_AUTO_MIGRATE", true) {
		if err := store.RunMigrations(ctx); err != nil {
			log.Fatalf("auto-migrate failed: %v", err)
		}
	}

	embedModel := envOr("MEMTWIG_CLOUD_EMBED_MODEL", "@cf/qwen/qwen3-embedding-0.6b")
	embCfg := config.EmbeddingsConfig{
		Provider:        embedProvider,
		Model:           embedModel,
		Dimensions:      envInt("MEMTWIG_CLOUD_EMBED_DIMENSIONS", defaultCloudEmbedDimensions(embedModel)),
		AccountID:       strings.TrimSpace(os.Getenv("CLOUDFLARE_ACCOUNT_ID")),
		APIKeyEnv:       envOr("MEMTWIG_CLOUD_EMBED_API_KEY_ENV", "CLOUDFLARE_API_TOKEN"),
		TimeoutMS:       envInt("MEMTWIG_CLOUD_EMBED_TIMEOUT_MS", 15000),
		CosineThreshold: envFloat("MEMTWIG_CLOUD_EMBED_COSINE_THRESHOLD", 0),
	}
	if strings.EqualFold(embCfg.Provider, "stub") && embCfg.CosineThreshold <= 0 {
		embCfg.CosineThreshold = embed.StubCosineThreshold
	}

	tenants, err := cloud.NewTenantManager(cloud.TenantManagerConfig{
		DataRoot:   dataRoot,
		MaxOpen:    envInt("MEMTWIG_CLOUD_MAX_OPEN_TENANTS", cloud.DefaultMaxOpenTenants),
		Embeddings: embCfg,
	})
	if err != nil {
		log.Fatalf("init tenant manager: %v", err)
	}
	defer func() { _ = tenants.Close() }()

	rl := cloud.NewRateLimiter(nil)
	// Forwarding headers (CF-Connecting-IP, X-Forwarded-For) are honoured only from these
	// CIDRs, e.g. the Traefik Docker network. Empty = key on RemoteAddr only.
	if err := rl.SetTrustedProxies(splitCSV(os.Getenv("MEMTWIG_CLOUD_TRUSTED_PROXIES"))); err != nil {
		log.Fatalf("invalid MEMTWIG_CLOUD_TRUSTED_PROXIES: %v", err)
	}
	rl.SetMaxBuckets(envInt("MEMTWIG_CLOUD_RATE_MAX_BUCKETS", cloud.DefaultMaxRateBuckets))

	sessions, err := cloud.NewSessionManager(cloud.SessionManagerConfig{
		Store:               store,
		Tenants:             tenants,
		Mailer:              mailer,
		RateLimiter:         rl,
		AppBaseURL:          appURL,
		AllowedOrigins:      rpOrigins,
		SecureCookie:        secureCookie,
		MaxTenants:          maxTenants,
		SignupMode:          envOr("MEMTWIG_CLOUD_SIGNUP_MODE", cloud.SignupModeOpen),
		AllowedSignupEmails: splitCSV(os.Getenv("MEMTWIG_CLOUD_ALLOWED_SIGNUP_EMAILS")),
		StaticInviteCodes:   splitCSV(os.Getenv("MEMTWIG_CLOUD_INVITE_CODES")),
		// Caps on signup mails (unknown emails only); logins are never globally capped. -1 = off.
		MaxSignupsPerHour:       envInt("MEMTWIG_CLOUD_MAX_SIGNUPS_PER_HOUR", cloud.DefaultMaxSignupsPerHour),
		MaxSignupsPerNetPerHour: envInt("MEMTWIG_CLOUD_MAX_SIGNUPS_PER_NET_PER_HOUR", cloud.DefaultMaxSignupsPerNetPerHour),
	})
	if err != nil {
		log.Fatalf("init session manager: %v", err)
	}

	passkeys, err := cloud.NewPasskeyService(cloud.PasskeyConfig{
		Store:         store,
		Sessions:      sessions,
		Tenants:       tenants,
		RateLimiter:   rl,
		RPID:          rpID,
		RPDisplayName: envOr("MEMTWIG_CLOUD_RP_NAME", "Memtwig Cloud"),
		RPOrigins:     rpOrigins,
	})
	if err != nil {
		log.Fatalf("init passkey service: %v", err)
	}

	signingKey, err := cloud.ParseOrGenerateEd25519Key(os.Getenv("MEMTWIG_CLOUD_SIGNING_KEY"))
	if err != nil {
		log.Fatalf("load signing key: %v", err)
	}

	oauthSrv, err := cloud.NewOAuthServer(cloud.OAuthConfig{
		Store:               store,
		Sessions:            sessions,
		RateLimiter:         rl,
		Issuer:              issuer,
		MaxDCRPerNetPerHour: envInt("MEMTWIG_CLOUD_MAX_DCR_PER_NET_PER_HOUR", cloud.DefaultMaxDCRPerNetPerHour),
		DCRAlertPerHour:     envInt("MEMTWIG_CLOUD_DCR_ALERT_PER_HOUR", cloud.DefaultDCRAlertPerHour),
		ResourceURL:         resourceURL,
		// Comma-separated extra accepted audiences for a domain migration
		// (e.g. https://app.memtwig.com/mcp next to https://mcp.memtwig.com/mcp).
		AdditionalResourceURLs: splitCSV(os.Getenv("MEMTWIG_CLOUD_EXTRA_RESOURCE_URLS")),
		LoginURL:               strings.TrimRight(appURL, "/") + "/login",
		AllowedRedirectHosts:   allowedRedirectHosts,
		SigningKey:             signingKey,
		KeyID:                  strings.TrimSpace(os.Getenv("MEMTWIG_CLOUD_SIGNING_KID")),
		SecureCookie:           secureCookie,
	})
	if err != nil {
		log.Fatalf("init oauth server: %v", err)
	}

	billing, err := cloud.NewBillingService(cloud.BillingConfig{
		Store:                      store,
		Sessions:                   sessions,
		StripeSecretKey:            os.Getenv("STRIPE_SECRET_KEY"),
		StripeWebhookSecret:        os.Getenv("STRIPE_WEBHOOK_SECRET"),
		DefaultPricePersonal:       os.Getenv("STRIPE_PRICE_PERSONAL"),
		PricePersonalAnnual:        os.Getenv("STRIPE_PRICE_PERSONAL_ANNUAL"),
		PricePro:                   os.Getenv("STRIPE_PRICE_PRO"),
		PolarAccessToken:           os.Getenv("POLAR_ACCESS_TOKEN"),
		PolarWebhookSecret:         os.Getenv("POLAR_WEBHOOK_SECRET"),
		PolarProductPersonal:       os.Getenv("POLAR_PRODUCT_PERSONAL"),
		PolarProductPersonalAnnual: os.Getenv("POLAR_PRODUCT_PERSONAL_ANNUAL"),
		PolarProductPro:            os.Getenv("POLAR_PRODUCT_PRO"),
		PolarSandbox:               envBool("POLAR_SANDBOX", false),
		SuccessURL:                 strings.TrimRight(appURL, "/") + "/billing?status=success",
		CancelURL:                  strings.TrimRight(appURL, "/") + "/billing?status=cancel",
		PortalReturnURL:            strings.TrimRight(appURL, "/") + "/billing",
		Stub:                       billingStub,
	})
	if err != nil {
		log.Fatalf("init billing service: %v", err)
	}

	llmProvider := envOr("MEMTWIG_CLOUD_LLM_PROVIDER", "none")
	llmCfg := config.LLMConfig{
		Provider:          llmProvider,
		Model:             strings.TrimSpace(os.Getenv("MEMTWIG_CLOUD_LLM_MODEL")),
		APIKeyEnv:         strings.TrimSpace(os.Getenv("MEMTWIG_CLOUD_LLM_API_KEY_ENV")),
		Endpoint:          strings.TrimSpace(os.Getenv("MEMTWIG_CLOUD_LLM_ENDPOINT")),
		ReasoningEffort:   strings.TrimSpace(os.Getenv("MEMTWIG_CLOUD_LLM_REASONING_EFFORT")),
		ZeroDataRetention: envBool("MEMTWIG_CLOUD_LLM_ZDR", strings.EqualFold(llmProvider, "openrouter")),
		TimeoutMS:         envInt("MEMTWIG_CLOUD_LLM_TIMEOUT_MS", 30000),
	}

	workers, err := cloud.NewWorkerPool(cloud.WorkerPoolConfig{
		Store:          store,
		Tenants:        tenants,
		LLM:            llmCfg,
		Workers:        workerCount,
		MaxTenantBytes: maxTenantBytes,
	})
	if err != nil {
		log.Fatalf("init worker pool: %v", err)
	}
	workers.Start(ctx)

	var maintWG sync.WaitGroup
	maintWG.Add(1)
	go func() {
		defer maintWG.Done()
		runMaintenanceLoops(ctx, store, tenants, billing, workers)
	}()

	srv, err := cloud.NewCloudServer(cloud.ServerConfig{
		Store:          store,
		Tenants:        tenants,
		Sessions:       sessions,
		Passkeys:       passkeys,
		OAuth:          oauthSrv,
		Billing:        billing,
		Workers:        workers,
		RateLimiter:    rl,
		MaxTenantBytes: maxTenantBytes,
		MaxImportBytes: maxImportBytes,
		ActiveStubs:    stubFlags.Active(),
		Version:        version,

		MCPAllowedOriginHosts: allowedMCPOriginHosts,
	})
	if err != nil {
		log.Fatalf("init cloud server: %v", err)
	}

	var handler http.Handler = srv
	if len(redirectFromHosts) > 0 {
		handler = withCanonicalHostRedirect(srv, appURL, redirectFromHosts)
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	log.Printf("memtwig-cloud %s listening on %s (max_tenants=%d, workers=%d, quota_mb=%d, llm=%s model=%s zdr=%v reasoning=%s)",
		version, addr, maxTenants, workerCount, maxTenantBytes/(1024*1024), llmCfg.Provider, llmCfg.Model, llmCfg.ZeroDataRetention, llmCfg.ReasoningEffort)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("http server error: %v", err)
	}
	workers.Wait()
	maintWG.Wait()
}

// buildMailerFromEnv fails closed unless MEMTWIG_CLOUD_STUB_MAILER=outbox, RESEND_API_KEY is set,
// or MEMTWIG_CLOUD_DEV_LOG_MAILER=true (Ugo A5 + Vera #5).
func buildMailerFromEnv() (cloud.Mailer, error) {
	if stubMode := strings.TrimSpace(os.Getenv("MEMTWIG_CLOUD_STUB_MAILER")); stubMode != "" {
		switch strings.ToLower(stubMode) {
		case "outbox":
			return cloud.NewOutboxMailer(envOr("MEMTWIG_CLOUD_STUB_MAILER_DIR", "/data/outbox"))
		default:
			return nil, fmt.Errorf("unsupported MEMTWIG_CLOUD_STUB_MAILER %q (supported: outbox)", stubMode)
		}
	}
	if key := strings.TrimSpace(os.Getenv("RESEND_API_KEY")); key != "" {
		return cloud.NewResendMailer(cloud.ResendMailerConfig{
			APIKey: key,
			From:   os.Getenv("MEMTWIG_CLOUD_MAIL_FROM"),
		})
	}
	if envBool("MEMTWIG_CLOUD_DEV_LOG_MAILER", false) {
		return cloud.LogMailer{AllowTokenLog: false}, nil
	}
	return nil, errors.New("RESEND_API_KEY is required (set MEMTWIG_CLOUD_STUB_MAILER=outbox for staging or MEMTWIG_CLOUD_DEV_LOG_MAILER=true for local dev)")
}

// validateAuthHostCoherence ensures login and OAuth consent share the same host so __Host- cookies work without redirect loops (Vera #3 + Ugo M1).
func validateAuthHostCoherence(issuer, appURL string) error {
	iu, err := url.Parse(issuer)
	if err != nil || iu.Host == "" {
		return fmt.Errorf("invalid MEMTWIG_CLOUD_ISSUER %q", issuer)
	}
	au, err := url.Parse(appURL)
	if err != nil || au.Host == "" {
		return fmt.Errorf("invalid MEMTWIG_CLOUD_APP_URL %q", appURL)
	}
	if !strings.EqualFold(iu.Host, au.Host) {
		return fmt.Errorf("MEMTWIG_CLOUD_APP_URL host (%s) must match MEMTWIG_CLOUD_ISSUER host (%s) for host-only __Host- session cookies", au.Host, iu.Host)
	}
	return nil
}

// withCanonicalHostRedirect permanently redirects configured legacy hosts (e.g. mcp.memtwig.com)
// to canonicalBaseURL (e.g. https://app.memtwig.com), preserving path, query, and HTTP method.
func withCanonicalHostRedirect(next http.Handler, canonicalBaseURL string, redirectFromHosts []string) http.Handler {
	canon, err := url.Parse(strings.TrimRight(strings.TrimSpace(canonicalBaseURL), "/"))
	if err != nil || canon.Scheme == "" || canon.Host == "" {
		return next
	}
	canonHost := normalizeHostOnly(canon.Host)
	from := make(map[string]struct{}, len(redirectFromHosts))
	for _, h := range redirectFromHosts {
		nh := normalizeHostOnly(h)
		if nh == "" || nh == canonHost {
			continue
		}
		from[nh] = struct{}{}
	}
	if len(from) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := from[normalizeHostOnly(r.Host)]; !ok {
			next.ServeHTTP(w, r)
			return
		}
		target := url.URL{
			Scheme:   canon.Scheme,
			Host:     canon.Host,
			Path:     r.URL.Path,
			RawPath:  r.URL.RawPath,
			RawQuery: r.URL.RawQuery,
		}
		if target.Path == "" {
			target.Path = "/"
		}
		status := http.StatusPermanentRedirect
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			status = http.StatusMovedPermanently
		}
		http.Redirect(w, r, target.String(), status)
	})
}

func normalizeHostOnly(hostport string) string {
	h := strings.TrimSpace(hostport)
	if h == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

func runMaintenanceLoops(ctx context.Context, store cloud.ControlPlaneStore, tenants *cloud.TenantManager, billing *cloud.BillingService, workers *cloud.WorkerPool) {
	evictTick := time.NewTicker(5 * time.Minute)
	trialTick := time.NewTicker(1 * time.Hour)
	curateTick := time.NewTicker(6 * time.Hour)
	defer evictTick.Stop()
	defer trialTick.Stop()
	defer curateTick.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-evictTick.C:
			tenants.EvictIdle()
		case <-trialTick.C:
			if n, err := billing.SweepExpiredTrials(ctx); err != nil {
				log.Printf("[cloud-maint] trial sweep error: %v", err)
			} else if n > 0 {
				log.Printf("[cloud-maint] downgraded %d expired trial tenant(s) to readonly", n)
			}
			if err := store.CleanupExpired(ctx, time.Now().UTC()); err != nil {
				log.Printf("[cloud-maint] cleanup expired error: %v", err)
			}
			if n, err := tenants.CleanupStaleImports(24 * time.Hour); err != nil {
				log.Printf("[cloud-maint] stale imports cleanup error: %v", err)
			} else if n > 0 {
				log.Printf("[cloud-maint] removed %d stale import staging file(s)", n)
			}
		case <-curateTick.C:
			if n, err := workers.EnqueueDirtyCurateJobs(ctx); err != nil {
				log.Printf("[cloud-maint] curate enqueue error: %v", err)
			} else if n > 0 {
				log.Printf("[cloud-maint] enqueued %d curate job(s)", n)
			}
		}
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// defaultCloudEmbedDimensions returns the Matryoshka truncation target for models trained
// for it (512) and 0 (no truncation, provider default) for everything else, e.g. bge-m3.
func defaultCloudEmbedDimensions(model string) int {
	if vecindex.SupportsMRL(model) {
		return 512
	}
	return 0
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return n
}

func envInt64(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fallback
	}
	return n
}

func envFloat(key string, fallback float64) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	return f
}

func envBool(key string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return b
}

func splitCSV(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func runInviteCLI(ctx context.Context, dbURL string, args []string) {
	fs := flag.NewFlagSet("invite", flag.ExitOnError)
	code := fs.String("code", "", "invite code (auto-generated if empty)")
	email := fs.String("email", "", "optional email restriction")
	maxUses := fs.Int("max-uses", 1, "maximum number of signups allowed for this code")
	expires := fs.Duration("expires", 0, "optional TTL (e.g. 168h for 7 days; 0 = never expires)")
	note := fs.String("note", "", "optional operator note")
	_ = fs.Parse(args)

	trimmedCode := strings.TrimSpace(*code)
	if trimmedCode == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		trimmedCode = "BETA-" + strings.ToUpper(hex.EncodeToString(b[:]))
	}

	store, err := cloud.NewPGStore(ctx, dbURL)
	if err != nil {
		log.Fatalf("init postgres store: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	var expiresAt *time.Time
	if *expires > 0 {
		ts := now.Add(*expires)
		expiresAt = &ts
	}
	inv := cloud.BetaInvite{
		Code:      trimmedCode,
		Email:     strings.TrimSpace(*email),
		MaxUses:   *maxUses,
		ExpiresAt: expiresAt,
		Note:      strings.TrimSpace(*note),
		CreatedAt: now,
	}
	if err := store.CreateInvite(ctx, inv); err != nil {
		log.Fatalf("create invite: %v", err)
	}
	fmt.Printf("created invite code=%s max_uses=%d email=%q\n", inv.Code, inv.MaxUses, inv.Email)
}
