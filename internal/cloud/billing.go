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

type BillingConfig struct {
	Store                ControlPlaneStore
	Sessions             *SessionManager
	StripeSecretKey      string
	StripeWebhookSecret  string
	StripeAPIBase        string
	DefaultPricePersonal string
	PricePersonalAnnual  string
	PricePro             string
	SuccessURL           string
	CancelURL            string
	PortalReturnURL      string
	HTTPClient           *http.Client
	Now                  func() time.Time
}

type BillingService struct {
	store                ControlPlaneStore
	sessions             *SessionManager
	secretKey            string
	webhookSecret        string
	apiBase              string
	defaultPricePersonal string
	pricePersonalAnnual  string
	pricePro             string
	successURL           string
	cancelURL            string
	portalReturnURL      string
	httpClient           *http.Client
	now                  func() time.Time
}

func NewBillingService(cfg BillingConfig) (*BillingService, error) {
	if cfg.Store == nil {
		return nil, errors.New("Store is required")
	}
	apiBase := strings.TrimRight(strings.TrimSpace(cfg.StripeAPIBase), "/")
	if apiBase == "" {
		apiBase = defaultStripeAPIBase
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &BillingService{
		store:                cfg.Store,
		sessions:             cfg.Sessions,
		secretKey:            strings.TrimSpace(cfg.StripeSecretKey),
		webhookSecret:        strings.TrimSpace(cfg.StripeWebhookSecret),
		apiBase:              apiBase,
		defaultPricePersonal: strings.TrimSpace(cfg.DefaultPricePersonal),
		pricePersonalAnnual:  strings.TrimSpace(cfg.PricePersonalAnnual),
		pricePro:             strings.TrimSpace(cfg.PricePro),
		successURL:           nonEmpty(cfg.SuccessURL, "https://app.memtwig.com/billing?status=success"),
		cancelURL:            nonEmpty(cfg.CancelURL, "https://app.memtwig.com/billing?status=cancel"),
		portalReturnURL:      nonEmpty(cfg.PortalReturnURL, "https://app.memtwig.com/billing"),
		httpClient:           client,
		now:                  nowFn,
	}, nil
}

// SweepExpiredTrials transitions expired trial tenants without active subscriptions to readonly.
func (b *BillingService) SweepExpiredTrials(ctx context.Context) (int, error) {
	return b.store.ExpireTrials(ctx, b.now().UTC())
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
	u, t, _, err := b.sessions.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if b.secretKey == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "billing_not_configured")
		return
	}

	var req struct {
		PriceID string `json:"price_id"`
		Annual  bool   `json:"annual"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req)

	priceID := strings.TrimSpace(req.PriceID)
	if priceID == "" {
		if req.Annual && b.pricePersonalAnnual != "" {
			priceID = b.pricePersonalAnnual
		} else {
			priceID = b.defaultPricePersonal
		}
	}
	if priceID == "" {
		writeJSONError(w, http.StatusBadRequest, "missing_price_id")
		return
	}

	form := url.Values{}
	form.Set("mode", "subscription")
	form.Set("success_url", b.successURL)
	form.Set("cancel_url", b.cancelURL)
	form.Set("client_reference_id", t.ID)
	form.Set("metadata[tenant_id]", t.ID)
	form.Set("metadata[user_id]", u.ID)
	form.Set("line_items[0][price]", priceID)
	form.Set("line_items[0][quantity]", "1")

	if sub, err := b.store.GetSubscriptionByTenant(r.Context(), t.ID); err == nil && sub.StripeCustomerID != "" {
		form.Set("customer", sub.StripeCustomerID)
	} else {
		form.Set("customer_email", u.Email)
	}

	var resp struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := b.stripePostForm(r.Context(), "/v1/checkout/sessions", form, &resp); err != nil {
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
	_, t, _, err := b.sessions.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if b.secretKey == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "billing_not_configured")
		return
	}
	sub, err := b.store.GetSubscriptionByTenant(r.Context(), t.ID)
	if err != nil || sub.StripeCustomerID == "" {
		writeJSONError(w, http.StatusNotFound, "no_stripe_customer")
		return
	}

	form := url.Values{}
	form.Set("customer", sub.StripeCustomerID)
	form.Set("return_url", b.portalReturnURL)

	var resp struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := b.stripePostForm(r.Context(), "/v1/billing_portal/sessions", form, &resp); err != nil {
		writeJSONError(w, http.StatusBadGateway, "stripe_portal_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"session_id": resp.ID,
		"url":        resp.URL,
	})
}

func (b *BillingService) stripePostForm(ctx context.Context, path string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiBase+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.secretKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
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
	if priceID != "" && priceID == b.pricePro {
		return "pro"
	}
	return "personal"
}

func (b *BillingService) processStripeEvent(ctx context.Context, eventType string, rawObj json.RawMessage, now time.Time) error {
	switch eventType {
	case "checkout.session.completed":
		var obj struct {
			ClientReferenceID string            `json:"client_reference_id"`
			Customer          string            `json:"customer"`
			Subscription      string            `json:"subscription"`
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
			return nil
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
		var obj struct {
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
				} `json:"data"`
			} `json:"items"`
		}
		if err := json.Unmarshal(rawObj, &obj); err != nil {
			return err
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
			return nil
		}

		status := obj.Status
		if eventType == "customer.subscription.deleted" {
			status = "canceled"
		}
		switch status {
		case "trialing", "active", "past_due", "canceled", "unpaid", "incomplete":
		default:
			status = "incomplete"
		}

		var priceID string
		if len(obj.Items.Data) > 0 {
			priceID = obj.Items.Data[0].Price.ID
		}
		var periodStart, periodEnd *time.Time
		if obj.CurrentPeriodStart > 0 {
			ts := time.Unix(obj.CurrentPeriodStart, 0).UTC()
			periodStart = &ts
		}
		if obj.CurrentPeriodEnd > 0 {
			ts := time.Unix(obj.CurrentPeriodEnd, 0).UTC()
			periodEnd = &ts
		}

		sub := Subscription{
			TenantID:             tenantID,
			StripeCustomerID:     obj.Customer,
			StripeSubscriptionID: obj.ID,
			StripePriceID:        priceID,
			Status:               status,
			CurrentPeriodStart:   periodStart,
			CurrentPeriodEnd:     periodEnd,
			CancelAtPeriodEnd:    obj.CancelAtPeriodEnd,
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

	case "invoice.paid":
		var obj struct {
			Customer     string `json:"customer"`
			Subscription string `json:"subscription"`
		}
		if err := json.Unmarshal(rawObj, &obj); err != nil {
			return err
		}
		sub, err := b.resolveSubscription(ctx, obj.Subscription, obj.Customer)
		if err != nil {
			return nil
		}
		sub.Status = "active"
		sub.UpdatedAt = now
		if err := b.store.UpsertSubscription(ctx, sub); err != nil {
			return err
		}
		return b.store.UpdateTenantPlanStatus(ctx, sub.TenantID, b.planForPrice(sub.StripePriceID), "active", nil, now)

	case "invoice.payment_failed":
		var obj struct {
			Customer     string `json:"customer"`
			Subscription string `json:"subscription"`
			AttemptCount int    `json:"attempt_count"`
		}
		if err := json.Unmarshal(rawObj, &obj); err != nil {
			return err
		}
		sub, err := b.resolveSubscription(ctx, obj.Subscription, obj.Customer)
		if err != nil {
			return nil
		}
		sub.Status = "past_due"
		sub.UpdatedAt = now
		if err := b.store.UpsertSubscription(ctx, sub); err != nil {
			return err
		}
		if obj.AttemptCount >= 3 {
			return b.store.UpdateTenantPlanStatus(ctx, sub.TenantID, "readonly", "readonly", nil, now)
		}
		return nil

	default:
		return nil
	}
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
