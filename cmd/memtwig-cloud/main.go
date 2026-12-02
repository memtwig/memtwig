package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/memtwig/memtwig/internal/cloud"
	"github.com/memtwig/memtwig/internal/config"
)

var version = "cloud-dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	addr := envOr("MEMTWIG_CLOUD_ADDR", ":8080")
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	dataRoot := envOr("MEMTWIG_CLOUD_DATA_ROOT", "/data/tenants")
	maxTenants := envInt("MEMTWIG_CLOUD_MAX_TENANTS", cloud.DefaultMaxTenants)
	workerCount := envInt("MEMTWIG_CLOUD_WORKERS", 2)

	issuer := envOr("MEMTWIG_CLOUD_ISSUER", "https://mcp.memtwig.com")
	resourceURL := envOr("MEMTWIG_CLOUD_RESOURCE_URL", strings.TrimRight(issuer, "/")+"/mcp")
	appURL := envOr("MEMTWIG_CLOUD_APP_URL", "https://app.memtwig.com")
	rpID := envOr("MEMTWIG_CLOUD_RP_ID", "memtwig.com")
	rpOrigins := splitCSV(envOr("MEMTWIG_CLOUD_RP_ORIGINS", appURL+","+issuer))
	secureCookie := envBool("MEMTWIG_CLOUD_SECURE_COOKIE", true)

	store, err := cloud.NewPGStore(ctx, dbURL)
	if err != nil {
		log.Fatalf("init postgres store: %v", err)
	}
	defer store.Close()

	embCfg := config.EmbeddingsConfig{
		Provider:  envOr("MEMTWIG_CLOUD_EMBED_PROVIDER", "none"),
		Model:     envOr("MEMTWIG_CLOUD_EMBED_MODEL", "@cf/baai/bge-m3"),
		AccountID: strings.TrimSpace(os.Getenv("CLOUDFLARE_ACCOUNT_ID")),
		APIKeyEnv: envOr("MEMTWIG_CLOUD_EMBED_API_KEY_ENV", "CLOUDFLARE_API_TOKEN"),
		TimeoutMS: envInt("MEMTWIG_CLOUD_EMBED_TIMEOUT_MS", 15000),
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

	sessions, err := cloud.NewSessionManager(cloud.SessionManagerConfig{
		Store:        store,
		Tenants:      tenants,
		AppBaseURL:   appURL,
		CookieDomain: strings.TrimSpace(os.Getenv("MEMTWIG_CLOUD_COOKIE_DOMAIN")),
		SecureCookie: secureCookie,
		MaxTenants:   maxTenants,
	})
	if err != nil {
		log.Fatalf("init session manager: %v", err)
	}

	passkeys, err := cloud.NewPasskeyService(cloud.PasskeyConfig{
		Store:         store,
		Sessions:      sessions,
		Tenants:       tenants,
		RPID:          rpID,
		RPDisplayName: envOr("MEMTWIG_CLOUD_RP_NAME", "Memtwig Cloud"),
		RPOrigins:     rpOrigins,
		MaxTenants:    maxTenants,
	})
	if err != nil {
		log.Fatalf("init passkey service: %v", err)
	}

	signingKey, err := cloud.ParseOrGenerateEd25519Key(os.Getenv("MEMTWIG_CLOUD_SIGNING_KEY"))
	if err != nil {
		log.Fatalf("load signing key: %v", err)
	}

	oauthSrv, err := cloud.NewOAuthServer(cloud.OAuthConfig{
		Store:        store,
		Sessions:     sessions,
		Issuer:       issuer,
		ResourceURL:  resourceURL,
		LoginURL:     strings.TrimRight(appURL, "/") + "/login",
		SigningKey:   signingKey,
		KeyID:        strings.TrimSpace(os.Getenv("MEMTWIG_CLOUD_SIGNING_KID")),
		SecureCookie: secureCookie,
	})
	if err != nil {
		log.Fatalf("init oauth server: %v", err)
	}

	billing, err := cloud.NewBillingService(cloud.BillingConfig{
		Store:                store,
		Sessions:             sessions,
		StripeSecretKey:      os.Getenv("STRIPE_SECRET_KEY"),
		StripeWebhookSecret:  os.Getenv("STRIPE_WEBHOOK_SECRET"),
		DefaultPricePersonal: os.Getenv("STRIPE_PRICE_PERSONAL"),
		PricePersonalAnnual:  os.Getenv("STRIPE_PRICE_PERSONAL_ANNUAL"),
		PricePro:             os.Getenv("STRIPE_PRICE_PRO"),
		SuccessURL:           strings.TrimRight(appURL, "/") + "/billing?status=success",
		CancelURL:            strings.TrimRight(appURL, "/") + "/billing?status=cancel",
		PortalReturnURL:      strings.TrimRight(appURL, "/") + "/billing",
	})
	if err != nil {
		log.Fatalf("init billing service: %v", err)
	}

	workers, err := cloud.NewWorkerPool(cloud.WorkerPoolConfig{
		Store:   store,
		Tenants: tenants,
		Workers: workerCount,
	})
	if err != nil {
		log.Fatalf("init worker pool: %v", err)
	}
	workers.Start(ctx)

	// Background maintenance: trial expiry sweep (hourly) + selective curate enqueue (every 6h).
	go runMaintenanceLoops(ctx, billing, workers)

	srv, err := cloud.NewCloudServer(cloud.ServerConfig{
		Store:    store,
		Tenants:  tenants,
		Sessions: sessions,
		Passkeys: passkeys,
		OAuth:    oauthSrv,
		Billing:  billing,
		Workers:  workers,
		Version:  version,
	})
	if err != nil {
		log.Fatalf("init cloud server: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv,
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

	log.Printf("memtwig-cloud %s listening on %s (max_tenants=%d, workers=%d)", version, addr, maxTenants, workerCount)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("http server error: %v", err)
	}
	workers.Wait()
}

func runMaintenanceLoops(ctx context.Context, billing *cloud.BillingService, workers *cloud.WorkerPool) {
	trialTick := time.NewTicker(1 * time.Hour)
	curateTick := time.NewTicker(6 * time.Hour)
	defer trialTick.Stop()
	defer curateTick.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-trialTick.C:
			if n, err := billing.SweepExpiredTrials(ctx); err != nil {
				log.Printf("[cloud-maint] trial sweep error: %v", err)
			} else if n > 0 {
				log.Printf("[cloud-maint] downgraded %d expired trial tenant(s) to readonly", n)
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
