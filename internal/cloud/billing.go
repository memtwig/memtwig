package cloud

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultStripeAPIBase     = "https://api.stripe.com"
	stripeWebhookTolerance   = 5 * time.Minute
	maxStripeWebhookBodySize = 1 * 1024 * 1024
)

// StripeSubscriptionSnapshot represents the authoritative subscription state fetched from Stripe.
// StripeAPIVersion pins the shape of every Stripe API response this service reads
// (sent as Stripe-Version on all calls), independent of the account default.
// Webhook payloads follow the endpoint's own version, so their parsing stays tolerant
// of both the pre-basil and basil shapes (stripeInvoiceRef, periodBounds).
const StripeAPIVersion = "2025-03-31.basil"

type StripeSubscriptionSnapshot struct {
	ID                 string            `json:"id"`
	Customer           string            `json:"customer"`
	Status             string            `json:"status"`
	CurrentPeriodStart int64             `json:"current_period_start"`
	CurrentPeriodEnd   int64             `json:"current_period_end"`
	CancelAtPeriodEnd  bool              `json:"cancel_at_period_end"`
	Metadata           map[string]string `json:"metadata"`
	Items              struct {
		Data []struct {
			Price struct {
				ID string `json:"id"`
			} `json:"price"`
			// Since 2025-03-31.basil the billing period lives on the subscription item.
			CurrentPeriodStart int64 `json:"current_period_start"`
			CurrentPeriodEnd   int64 `json:"current_period_end"`
		} `json:"data"`
	} `json:"items"`
}

// periodBounds returns the current billing period from the top level (pre-basil) or
// from the first item (basil and later).
func (s StripeSubscriptionSnapshot) periodBounds() (start, end int64) {
	start, end = s.CurrentPeriodStart, s.CurrentPeriodEnd
	if len(s.Items.Data) > 0 {
		if start == 0 {
			start = s.Items.Data[0].CurrentPeriodStart
		}
		if end == 0 {
			end = s.Items.Data[0].CurrentPeriodEnd
		}
	}
	return start, end
}

func (s StripeSubscriptionSnapshot) PriceID() string {
	if len(s.Items.Data) > 0 {
		return s.Items.Data[0].Price.ID
	}
	return ""
}

type BillingConfig struct {
	Store                      ControlPlaneStore
	Sessions                   *SessionManager
	StripeSecretKey            string
	StripeWebhookSecret        string
	StripeAPIBase              string
	DefaultPricePersonal       string
	PricePersonalAnnual        string
	PricePro                   string
	PolarAccessToken           string
	PolarWebhookSecret         string
	PolarProductPersonal       string
	PolarProductPersonalAnnual string
	PolarProductPro            string
	PolarAPIBase               string
	PolarSandbox               bool
	SuccessURL                 string
	CancelURL                  string
	PortalReturnURL            string
	HTTPClient                 *http.Client
	// FetchSubscription optionally overrides GET /v1/subscriptions/{id} (useful in offline tests).
	FetchSubscription func(ctx context.Context, subID string) (StripeSubscriptionSnapshot, error)
	// Stub replaces every Stripe call with local simulated checkout/portal pages
	// (staging only, MEMTWIG_CLOUD_BILLING_STUB=true; see stub_billing.go).
	Stub bool
	Now  func() time.Time
}

type BillingService struct {
	store                      ControlPlaneStore
	sessions                   *SessionManager
	secretKey                  string
	webhookSecret              string
	apiBase                    string
	defaultPricePersonal       string
	pricePersonalAnnual        string
	pricePro                   string
	polarAccessToken           string
	polarWebhookSecret         string
	polarProductPersonal       string
	polarProductPersonalAnnual string
	polarProductPro            string
	polarAPIBase               string
	successURL                 string
	cancelURL                  string
	portalReturnURL            string
	httpClient                 *http.Client
	fetchSubscription          func(ctx context.Context, subID string) (StripeSubscriptionSnapshot, error)
	stub                       *billingStub
	now                        func() time.Time
}

func NewBillingService(cfg BillingConfig) (*BillingService, error) {
	if cfg.Store == nil {
		return nil, errors.New("Store is required")
	}
	apiBase := strings.TrimRight(strings.TrimSpace(cfg.StripeAPIBase), "/")
	if apiBase == "" {
		apiBase = defaultStripeAPIBase
	}
	polarAPIBase := strings.TrimRight(strings.TrimSpace(cfg.PolarAPIBase), "/")
	if polarAPIBase == "" {
		if cfg.PolarSandbox {
			polarAPIBase = defaultPolarSandboxAPIBase
		} else {
			polarAPIBase = defaultPolarAPIBase
		}
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	b := &BillingService{
		store:                      cfg.Store,
		sessions:                   cfg.Sessions,
		secretKey:                  strings.TrimSpace(cfg.StripeSecretKey),
		webhookSecret:              strings.TrimSpace(cfg.StripeWebhookSecret),
		apiBase:                    apiBase,
		defaultPricePersonal:       strings.TrimSpace(cfg.DefaultPricePersonal),
		pricePersonalAnnual:        strings.TrimSpace(cfg.PricePersonalAnnual),
		pricePro:                   strings.TrimSpace(cfg.PricePro),
		polarAccessToken:           strings.TrimSpace(cfg.PolarAccessToken),
		polarWebhookSecret:         strings.TrimSpace(cfg.PolarWebhookSecret),
		polarProductPersonal:       strings.TrimSpace(cfg.PolarProductPersonal),
		polarProductPersonalAnnual: strings.TrimSpace(cfg.PolarProductPersonalAnnual),
		polarProductPro:            strings.TrimSpace(cfg.PolarProductPro),
		polarAPIBase:               polarAPIBase,
		successURL:                 nonEmpty(cfg.SuccessURL, "https://app.memtwig.com/billing?status=success"),
		cancelURL:                  nonEmpty(cfg.CancelURL, "https://app.memtwig.com/billing?status=cancel"),
		portalReturnURL:            nonEmpty(cfg.PortalReturnURL, "https://app.memtwig.com/billing"),
		httpClient:                 client,
		fetchSubscription:          cfg.FetchSubscription,
		now:                        nowFn,
	}
	if cfg.Stub {
		b.enableStub()
	}
	return b, nil
}

// SweepExpiredTrials transitions expired trial tenants (with trial_ends_at set and elapsed) without active subscriptions to readonly.
func (b *BillingService) SweepExpiredTrials(ctx context.Context) (int, error) {
	return b.store.ExpireTrials(ctx, b.now().UTC())
}

// resolveAllowedPrice maps a server-controlled plan key to a configured Stripe Price ID.
// Arbitrary client-supplied Stripe price IDs are rejected (Ugo A1).
func (b *BillingService) resolveAllowedPrice(planKey string, annual bool) (string, error) {
	if b.polarEnabled() {
		return b.resolveAllowedPolarProduct(planKey, annual)
	}
	key := strings.ToLower(strings.TrimSpace(planKey))
	switch key {
	case "", "personal", "personal_monthly":
		if annual && b.pricePersonalAnnual != "" {
			return b.pricePersonalAnnual, nil
		}
		if b.defaultPricePersonal == "" {
			return "", errors.New("personal_monthly price not configured")
		}
		return b.defaultPricePersonal, nil
	case "personal_annual":
		if b.pricePersonalAnnual == "" {
			return "", errors.New("personal_annual price not configured")
		}
		return b.pricePersonalAnnual, nil
	case "pro":
		if b.pricePro == "" {
			return "", errors.New("pro price not configured")
		}
		return b.pricePro, nil
	default:
		return "", errors.New("invalid_plan")
	}
}

// HandleCreateCheckout handles POST /api/v1/billing/checkout.
func (b *BillingService) HandleCreateCheckout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if b.sessions == nil {
		writeJSONError(w, http.StatusInternalServerError, "session_manager_unavailable")
		return
	}
	if !b.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	u, t, _, err := b.sessions.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !b.polarEnabled() && b.secretKey == "" && b.stub == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "billing_not_configured")
		return
	}

	var req struct {
		Plan   string `json:"plan"`
		Annual bool   `json:"annual"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSONError(w, http.StatusBadRequest, "invalid_json")
		return
	}

	priceID, err := b.resolveAllowedPrice(req.Plan, req.Annual)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	existing, subErr := b.store.GetSubscriptionByTenant(r.Context(), t.ID)
	if subErr == nil && existing.StripeSubscriptionID != "" && subscriptionBlocksCheckout(existing.Status) {
		// Plan changes go through the billing portal; a second checkout would bill twice.
		writeJSONError(w, http.StatusConflict, "subscription_already_active")
		return
	}

	if b.stub != nil {
		writeJSON(w, http.StatusOK, map[string]string{
			"session_id": "cs_stub",
			"url":        stubCheckoutPath + "?" + url.Values{"price": {priceID}}.Encode(),
		})
		return
	}
	if b.polarEnabled() {
		b.handleCreatePolarCheckout(w, r, u, t, priceID, req.Plan, req.Annual)
		return
	}

	form := url.Values{}
	form.Set("mode", "subscription")
	form.Set("success_url", b.successURL)
	form.Set("cancel_url", b.cancelURL)
	form.Set("client_reference_id", t.ID)
	form.Set("metadata[tenant_id]", t.ID)
	form.Set("metadata[user_id]", u.ID)
	form.Set("subscription_data[metadata][tenant_id]", t.ID)
	form.Set("subscription_data[metadata][user_id]", u.ID)
	form.Set("line_items[0][price]", priceID)
	form.Set("line_items[0][quantity]", "1")

	if subErr == nil && existing.StripeCustomerID != "" {
		form.Set("customer", existing.StripeCustomerID)
	} else {
		form.Set("customer_email", u.Email)
	}

	var resp struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	// Same tenant + price within a 10-minute window reuses one Checkout Session
	// (double click, two tabs), so it can be paid only once.
	idemKey := fmt.Sprintf("memtwig-checkout-%s-%s-%d", t.ID, priceID, b.now().UTC().Unix()/600)
	if err := b.stripePostForm(r.Context(), "/v1/checkout/sessions", form, &resp, idemKey); err != nil {
		writeJSONError(w, http.StatusBadGateway, "stripe_checkout_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"session_id": resp.ID,
		"url":        resp.URL,
	})
}

// HandleCreatePortal handles POST /api/v1/billing/portal.
func (b *BillingService) HandleCreatePortal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if b.sessions == nil {
		writeJSONError(w, http.StatusInternalServerError, "session_manager_unavailable")
		return
	}
	if !b.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	_, t, _, err := b.sessions.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !b.polarEnabled() && b.secretKey == "" && b.stub == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "billing_not_configured")
		return
	}
	sub, err := b.store.GetSubscriptionByTenant(r.Context(), t.ID)
	if err != nil || sub.StripeCustomerID == "" {
		writeJSONError(w, http.StatusNotFound, "no_stripe_customer")
		return
	}

	if b.stub != nil {
		writeJSON(w, http.StatusOK, map[string]string{"session_id": "bps_stub", "url": stubPortalPath})
		return
	}
	if b.polarEnabled() {
		b.handleCreatePolarPortal(w, r, sub.StripeCustomerID)
		return
	}

	form := url.Values{}
	form.Set("customer", sub.StripeCustomerID)
	form.Set("return_url", b.portalReturnURL)

	var resp struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := b.stripePostForm(r.Context(), "/v1/billing_portal/sessions", form, &resp, ""); err != nil {
		writeJSONError(w, http.StatusBadGateway, "stripe_portal_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"session_id": resp.ID,
		"url":        resp.URL,
	})
}

func (b *BillingService) stripePostForm(ctx context.Context, path string, form url.Values, out any, idempotencyKey string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiBase+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.secretKey)
	req.Header.Set("Stripe-Version", StripeAPIVersion)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("stripe HTTP %d: %s", resp.StatusCode, string(body))
	}
	return json.Unmarshal(body, out)
}

func (b *BillingService) getStripeSubscription(ctx context.Context, subID string) (StripeSubscriptionSnapshot, error) {
	if b.stub != nil {
		return b.stub.get(subID)
	}
	if b.fetchSubscription != nil {
		return b.fetchSubscription(ctx, subID)
	}
	if b.secretKey == "" {
		return StripeSubscriptionSnapshot{}, errors.New("stripe secret key not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.apiBase+"/v1/subscriptions/"+url.PathEscape(subID), nil)
	if err != nil {
		return StripeSubscriptionSnapshot{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.secretKey)
	req.Header.Set("Stripe-Version", StripeAPIVersion)
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return StripeSubscriptionSnapshot{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return StripeSubscriptionSnapshot{}, err
	}
	if resp.StatusCode >= 300 {
		return StripeSubscriptionSnapshot{}, fmt.Errorf("stripe GET subscription HTTP %d: %s", resp.StatusCode, string(body))
	}
	var snap StripeSubscriptionSnapshot
	if err := json.Unmarshal(body, &snap); err != nil {
		return StripeSubscriptionSnapshot{}, err
	}
	return snap, nil
}

// VerifyStripeSignature verifies Stripe-Signature HMAC-SHA256 with timestamp tolerance <= 5m.
func VerifyStripeSignature(payload []byte, sigHeader, secret string, now time.Time) error {
	if strings.TrimSpace(secret) == "" {
		return errors.New("webhook secret not configured")
	}
	var timestamp int64
	var signatures []string
	for _, part := range strings.Split(sigHeader, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			ts, err := strconv.ParseInt(kv[1], 10, 64)
			if err != nil {
				return errors.New("invalid signature timestamp")
			}
			timestamp = ts
		case "v1":
			signatures = append(signatures, kv[1])
		}
	}
	if timestamp == 0 || len(signatures) == 0 {
		return errors.New("missing timestamp or v1 signature")
	}
	age := now.UTC().Sub(time.Unix(timestamp, 0).UTC())
	if age < -stripeWebhookTolerance || age > stripeWebhookTolerance {
		return errors.New("signature timestamp outside tolerance")
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	mac.Write([]byte("."))
	mac.Write(payload)
	expected := mac.Sum(nil)

	for _, sigHex := range signatures {
		sigBytes, err := hex.DecodeString(sigHex)
		if err != nil {
			continue
		}
		if hmac.Equal(sigBytes, expected) {
			return nil
		}
	}
	return errors.New("signature mismatch")
}

// HandleWebhook handles POST /webhooks/stripe.
func (b *BillingService) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxStripeWebhookBodySize+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "read_error")
		return
	}
	if len(body) > maxStripeWebhookBodySize {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "payload_too_large")
		return
	}

	now := b.now().UTC()
	if err := VerifyStripeSignature(body, r.Header.Get("Stripe-Signature"), b.webhookSecret, now); err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid_signature")
		return
	}

	var event struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		Data struct {
			Object json.RawMessage `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil || event.ID == "" || event.Type == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_event")
		return
	}

	already, err := b.store.BeginStripeEvent(r.Context(), event.ID, event.Type, now)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if already {
		writeJSON(w, http.StatusOK, map[string]any{"received": true, "duplicate": true})
		return
	}

	if err := b.processStripeEvent(r.Context(), event.Type, event.Data.Object, now); err != nil {
		_ = b.store.FinishStripeEvent(r.Context(), event.ID, "failed", err.Error(), now)
		writeJSONError(w, http.StatusInternalServerError, "event_processing_failed")
		return
	}
	_ = b.store.FinishStripeEvent(r.Context(), event.ID, "processed", "", now)
	writeJSON(w, http.StatusOK, map[string]any{"received": true, "duplicate": false})
}

func (b *BillingService) planForPrice(priceID string) string {
	if priceID != "" && (priceID == b.pricePro || priceID == b.polarProductPro) {
		return "pro"
	}
	return "personal"
}

// subscriptionBlocksCheckout reports whether a stored subscription is live enough
// that a new Checkout Session would create a second paid subscription.
func subscriptionBlocksCheckout(status string) bool {
	switch status {
	case "active", "trialing", "past_due":
		return true
	}
	return false
}

func normalizeSubscriptionStatus(status string) string {
	switch status {
	case "trialing", "active", "past_due", "canceled", "unpaid", "incomplete":
		return status
	case "paused", "incomplete_expired":
		return "canceled"
	default:
		return "incomplete"
	}
}

func (b *BillingService) applySubscriptionSnapshot(ctx context.Context, tenantID string, snap StripeSubscriptionSnapshot, now time.Time) error {
	status := normalizeSubscriptionStatus(snap.Status)
	priceID := snap.PriceID()
	var periodStart, periodEnd *time.Time
	periodStartUnix, periodEndUnix := snap.periodBounds()
	if periodStartUnix > 0 {
		ts := time.Unix(periodStartUnix, 0).UTC()
		periodStart = &ts
	}
	if periodEndUnix > 0 {
		ts := time.Unix(periodEndUnix, 0).UTC()
		periodEnd = &ts
	}

	sub := Subscription{
		TenantID:             tenantID,
		StripeCustomerID:     snap.Customer,
		StripeSubscriptionID: snap.ID,
		StripePriceID:        priceID,
		Status:               status,
		CurrentPeriodStart:   periodStart,
		CurrentPeriodEnd:     periodEnd,
		CancelAtPeriodEnd:    snap.CancelAtPeriodEnd,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	if err := b.store.UpsertSubscription(ctx, sub); err != nil {
		return err
	}

	switch status {
	case "active", "trialing":
		return b.store.UpdateTenantPlanStatus(ctx, tenantID, b.planForPrice(priceID), "active", nil, now)
	case "canceled", "unpaid":
		return b.store.UpdateTenantPlanStatus(ctx, tenantID, "readonly", "readonly", nil, now)
	}
	return nil
}

func (b *BillingService) processStripeEvent(ctx context.Context, eventType string, rawObj json.RawMessage, now time.Time) error {
	switch eventType {
	case "checkout.session.completed":
		var obj struct {
			ClientReferenceID string            `json:"client_reference_id"`
			Customer          string            `json:"customer"`
			Subscription      string            `json:"subscription"`
			PaymentStatus     string            `json:"payment_status"`
			Metadata          map[string]string `json:"metadata"`
		}
		if err := json.Unmarshal(rawObj, &obj); err != nil {
			return err
		}
		tenantID := strings.TrimSpace(obj.ClientReferenceID)
		if tenantID == "" {
			tenantID = strings.TrimSpace(obj.Metadata["tenant_id"])
		}
		if tenantID == "" || obj.Customer == "" {
			return errors.New("checkout session missing tenant_id or customer")
		}
		// Only activate when payment is actually paid or no_payment_required (e.g. 100% coupon/trial).
		if obj.PaymentStatus != "paid" && obj.PaymentStatus != "no_payment_required" {
			return nil
		}
		if obj.Subscription != "" {
			if snap, err := b.getStripeSubscription(ctx, obj.Subscription); err == nil {
				if snap.Customer == "" {
					snap.Customer = obj.Customer
				}
				return b.applySubscriptionSnapshot(ctx, tenantID, snap, now)
			}
		}
		sub := Subscription{
			TenantID:             tenantID,
			StripeCustomerID:     obj.Customer,
			StripeSubscriptionID: obj.Subscription,
			Status:               "active",
			CreatedAt:            now,
			UpdatedAt:            now,
		}
		if err := b.store.UpsertSubscription(ctx, sub); err != nil {
			return err
		}
		return b.store.UpdateTenantPlanStatus(ctx, tenantID, "personal", "active", nil, now)

	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted":
		var obj StripeSubscriptionSnapshot
		if err := json.Unmarshal(rawObj, &obj); err != nil {
			return err
		}
		if eventType == "customer.subscription.deleted" {
			obj.Status = "canceled"
		}
		// Re-read authoritative state from Stripe to guard against out-of-order delivery (Ugo A2).
		// If the live read fails, error out so Stripe retries instead of trusting a possibly stale payload (Ugo R3).
		if obj.ID != "" {
			live, err := b.getStripeSubscription(ctx, obj.ID)
			if err != nil {
				return fmt.Errorf("fetch live subscription on %s: %w", eventType, err)
			}
			obj = live
		}

		tenantID := strings.TrimSpace(obj.Metadata["tenant_id"])
		if tenantID == "" && obj.ID != "" {
			if prev, err := b.store.GetSubscriptionByStripeSub(ctx, obj.ID); err == nil {
				tenantID = prev.TenantID
			}
		}
		if tenantID == "" && obj.Customer != "" {
			if prev, err := b.store.GetSubscriptionByStripeCustomer(ctx, obj.Customer); err == nil {
				tenantID = prev.TenantID
			}
		}
		if tenantID == "" {
			// Return error so Stripe retries after checkout.session.completed links the tenant (Vera #7 / Ugo A2).
			return errors.New("tenant_id not yet resolvable for subscription")
		}
		return b.applySubscriptionSnapshot(ctx, tenantID, obj, now)

	case "invoice.paid":
		var obj stripeInvoiceRef
		if err := json.Unmarshal(rawObj, &obj); err != nil {
			return err
		}
		obj.Subscription = obj.subscriptionID()
		sub, err := b.resolveSubscription(ctx, obj.Subscription, obj.Customer)
		if err != nil {
			return errors.New("subscription not yet resolvable for invoice.paid")
		}
		// Always reconcile against live Stripe subscription so late invoice.paid never reactivates a canceled tenant!
		if obj.Subscription != "" {
			live, err := b.getStripeSubscription(ctx, obj.Subscription)
			if err != nil {
				return fmt.Errorf("fetch live subscription on invoice.paid: %w", err)
			}
			return b.applySubscriptionSnapshot(ctx, sub.TenantID, live, now)
		}
		// If no subscription ID on invoice, never reactivate a canceled/unpaid subscription.
		if sub.Status == "canceled" || sub.Status == "unpaid" {
			return nil
		}
		sub.Status = "active"
		sub.UpdatedAt = now
		if err := b.store.UpsertSubscription(ctx, sub); err != nil {
			return err
		}
		return b.store.UpdateTenantPlanStatus(ctx, sub.TenantID, b.planForPrice(sub.StripePriceID), "active", nil, now)

	case "invoice.payment_failed":
		var obj stripeInvoiceRef
		if err := json.Unmarshal(rawObj, &obj); err != nil {
			return err
		}
		obj.Subscription = obj.subscriptionID()
		sub, err := b.resolveSubscription(ctx, obj.Subscription, obj.Customer)
		if err != nil {
			return errors.New("subscription not yet resolvable for invoice.payment_failed")
		}
		// Decide only from the live subscription: a late or retried payment_failed must not
		// downgrade a tenant that Stripe now reports active. Stripe itself moves the
		// subscription to unpaid/canceled when dunning is exhausted (Ugo R3).
		if obj.Subscription != "" {
			live, err := b.getStripeSubscription(ctx, obj.Subscription)
			if err != nil {
				return fmt.Errorf("fetch live subscription on invoice.payment_failed: %w", err)
			}
			return b.applySubscriptionSnapshot(ctx, sub.TenantID, live, now)
		}
		// No subscription id on the invoice: record past_due only, never downgrade on attempt_count.
		if sub.Status == "canceled" || sub.Status == "unpaid" {
			return nil
		}
		sub.Status = "past_due"
		sub.UpdatedAt = now
		return b.store.UpsertSubscription(ctx, sub)

	default:
		return nil
	}
}

// stripeInvoiceRef reads the subscription id of an invoice for both webhook API shapes:
// top-level "subscription" (API versions before 2025-03-31.basil) and
// parent.subscription_details.subscription (basil and later), so the live-state
// reconciliation runs whatever version the webhook endpoint is pinned to.
type stripeInvoiceRef struct {
	Customer     string `json:"customer"`
	Subscription string `json:"subscription"`
	Parent       struct {
		SubscriptionDetails struct {
			Subscription string `json:"subscription"`
		} `json:"subscription_details"`
	} `json:"parent"`
}

func (o stripeInvoiceRef) subscriptionID() string {
	if o.Subscription != "" {
		return o.Subscription
	}
	return o.Parent.SubscriptionDetails.Subscription
}

func (b *BillingService) resolveSubscription(ctx context.Context, subID, custID string) (Subscription, error) {
	if subID != "" {
		if sub, err := b.store.GetSubscriptionByStripeSub(ctx, subID); err == nil {
			return sub, nil
		}
	}
	if custID != "" {
		return b.store.GetSubscriptionByStripeCustomer(ctx, custID)
	}
	return Subscription{}, ErrNotFound
}
