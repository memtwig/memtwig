package cloud

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPolarAPIBase        = "https://api.polar.sh"
	defaultPolarSandboxAPIBase = "https://sandbox-api.polar.sh"
	polarWebhookTolerance      = 5 * time.Minute
	maxPolarWebhookBodySize    = 1 * 1024 * 1024
)

// polarEnabled reports whether Polar is the active billing provider.
// Stub mode always takes precedence over real providers.
func (b *BillingService) polarEnabled() bool {
	return b != nil && b.stub == nil && b.polarAccessToken != ""
}

func (b *BillingService) resolveAllowedPolarProduct(planKey string, annual bool) (string, error) {
	key := strings.ToLower(strings.TrimSpace(planKey))
	switch key {
	case "", "personal", "personal_monthly":
		if annual && b.polarProductPersonalAnnual != "" {
			return b.polarProductPersonalAnnual, nil
		}
		if b.polarProductPersonal == "" {
			return "", errors.New("personal_monthly product not configured")
		}
		return b.polarProductPersonal, nil
	case "personal_annual":
		if b.polarProductPersonalAnnual == "" {
			return "", errors.New("personal_annual product not configured")
		}
		return b.polarProductPersonalAnnual, nil
	case "pro":
		if b.polarProductPro == "" {
			return "", errors.New("pro product not configured")
		}
		return b.polarProductPro, nil
	default:
		return "", errors.New("invalid_plan")
	}
}

func normalizePolarPlanMetadata(planKey string, annual bool) string {
	key := strings.ToLower(strings.TrimSpace(planKey))
	switch key {
	case "", "personal", "personal_monthly":
		if annual {
			return "personal_annual"
		}
		return "personal"
	case "personal_annual":
		return "personal_annual"
	case "pro":
		return "pro"
	default:
		return key
	}
}

func (b *BillingService) handleCreatePolarCheckout(w http.ResponseWriter, r *http.Request, u User, t Tenant, productID, planKey string, annual bool) {
	payload := map[string]any{
		"products":       []string{productID},
		"success_url":    b.successURL,
		"customer_email": u.Email,
		"metadata": map[string]string{
			"tenant_id": t.ID,
			"plan":      normalizePolarPlanMetadata(planKey, annual),
		},
	}

	var resp struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := b.polarPostJSON(r.Context(), "/v1/checkouts/", payload, &resp); err != nil {
		writeJSONError(w, http.StatusBadGateway, "polar_checkout_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"checkout_id": resp.ID,
		"session_id":  resp.ID,
		"url":         resp.URL,
	})
}

func (b *BillingService) handleCreatePolarPortal(w http.ResponseWriter, r *http.Request, customerID string) {
	payload := map[string]string{
		"customer_id": customerID,
	}

	var resp struct {
		ID                string `json:"id"`
		CustomerPortalURL string `json:"customer_portal_url"`
	}
	if err := b.polarPostJSON(r.Context(), "/v1/customer-sessions/", payload, &resp); err != nil {
		writeJSONError(w, http.StatusBadGateway, "polar_portal_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"session_id": resp.ID,
		"url":        resp.CustomerPortalURL,
	})
}

func (b *BillingService) polarPostJSON(ctx context.Context, path string, payload any, out any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.polarAPIBase+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.polarAccessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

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
		return fmt.Errorf("polar HTTP %d: %s", resp.StatusCode, string(body))
	}
	return json.Unmarshal(body, out)
}

func decodeBase64Flexible(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func polarSigningKeys(secret string) [][]byte {
	s := strings.TrimSpace(secret)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "whsec_") {
		trimmed := strings.TrimPrefix(s, "whsec_")
		if decoded, err := decodeBase64Flexible(trimmed); err == nil && len(decoded) > 0 {
			return [][]byte{decoded}
		}
		return [][]byte{[]byte(s)}
	}
	if strings.HasPrefix(s, "polar_whs_") {
		// Polar SDKs pass the full secret string as raw bytes, while Standard Webhooks
		// integrations may base64-decode the suffix after polar_whs_.
		keys := [][]byte{[]byte(s)}
		trimmed := strings.TrimPrefix(s, "polar_whs_")
		if decoded, err := decodeBase64Flexible(trimmed); err == nil && len(decoded) > 0 {
			keys = append(keys, decoded)
		}
		return keys
	}
	return [][]byte{[]byte(s)}
}

// VerifyPolarWebhookSignature verifies Standard Webhooks HMAC-SHA256 signatures
// (webhook-id, webhook-timestamp, webhook-signature) with a ±5 minute timestamp tolerance.
func VerifyPolarWebhookSignature(payload []byte, webhookID, webhookTimestamp, webhookSignature, secret string, now time.Time) error {
	keys := polarSigningKeys(secret)
	if len(keys) == 0 {
		return errors.New("webhook secret not configured")
	}
	webhookID = strings.TrimSpace(webhookID)
	webhookTimestamp = strings.TrimSpace(webhookTimestamp)
	webhookSignature = strings.TrimSpace(webhookSignature)
	if webhookID == "" || webhookTimestamp == "" || webhookSignature == "" {
		return errors.New("missing webhook signature headers")
	}

	ts, err := strconv.ParseInt(webhookTimestamp, 10, 64)
	if err != nil || ts <= 0 {
		return errors.New("invalid webhook timestamp")
	}
	age := now.UTC().Sub(time.Unix(ts, 0).UTC())
	if age < -polarWebhookTolerance || age > polarWebhookTolerance {
		return errors.New("signature timestamp outside tolerance")
	}

	var sigs [][]byte
	for _, token := range strings.Fields(webhookSignature) {
		kv := strings.SplitN(token, ",", 2)
		if len(kv) != 2 || kv[0] != "v1" || kv[1] == "" {
			continue
		}
		sigBytes, err := decodeBase64Flexible(kv[1])
		if err != nil {
			continue
		}
		sigs = append(sigs, sigBytes)
	}
	if len(sigs) == 0 {
		return errors.New("missing v1 signature")
	}

	for _, key := range keys {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(webhookID))
		mac.Write([]byte("."))
		mac.Write([]byte(webhookTimestamp))
		mac.Write([]byte("."))
		mac.Write(payload)
		expected := mac.Sum(nil)
		for _, sigBytes := range sigs {
			if hmac.Equal(sigBytes, expected) {
				return nil
			}
		}
	}
	return errors.New("signature mismatch")
}

// HandlePolarWebhook handles POST /webhooks/polar (Standard Webhooks).
func (b *BillingService) HandlePolarWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPolarWebhookBodySize+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "read_error")
		return
	}
	if len(body) > maxPolarWebhookBodySize {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "payload_too_large")
		return
	}

	now := b.now().UTC()
	webhookID := strings.TrimSpace(r.Header.Get("webhook-id"))
	webhookTimestamp := strings.TrimSpace(r.Header.Get("webhook-timestamp"))
	webhookSignature := strings.TrimSpace(r.Header.Get("webhook-signature"))
	if err := VerifyPolarWebhookSignature(body, webhookID, webhookTimestamp, webhookSignature, b.polarWebhookSecret, now); err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid_signature")
		return
	}

	var event struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil || strings.TrimSpace(event.Type) == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_event")
		return
	}

	eventKey := "polar:" + webhookID
	already, err := b.store.BeginStripeEvent(r.Context(), eventKey, event.Type, now)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if already {
		writeJSON(w, http.StatusOK, map[string]any{"received": true, "duplicate": true})
		return
	}

	if err := b.processPolarEvent(r.Context(), event.Type, event.Data, now); err != nil {
		_ = b.store.FinishStripeEvent(r.Context(), eventKey, "failed", err.Error(), now)
		writeJSONError(w, http.StatusInternalServerError, "event_processing_failed")
		return
	}
	_ = b.store.FinishStripeEvent(r.Context(), eventKey, "processed", "", now)
	writeJSON(w, http.StatusOK, map[string]any{"received": true, "duplicate": false})
}

type polarSubscriptionEvent struct {
	ID                 string         `json:"id"`
	Status             string         `json:"status"`
	CustomerID         string         `json:"customer_id"`
	ProductID          string         `json:"product_id"`
	CurrentPeriodStart *string        `json:"current_period_start"`
	CurrentPeriodEnd   *string        `json:"current_period_end"`
	CancelAtPeriodEnd  bool           `json:"cancel_at_period_end"`
	Metadata           map[string]any `json:"metadata"`
	Customer           *struct {
		ID string `json:"id"`
	} `json:"customer"`
	Product *struct {
		ID string `json:"id"`
	} `json:"product"`
}

func (e polarSubscriptionEvent) customerID() string {
	if id := strings.TrimSpace(e.CustomerID); id != "" {
		return id
	}
	if e.Customer != nil {
		return strings.TrimSpace(e.Customer.ID)
	}
	return ""
}

func (e polarSubscriptionEvent) productID() string {
	if id := strings.TrimSpace(e.ProductID); id != "" {
		return id
	}
	if e.Product != nil {
		return strings.TrimSpace(e.Product.ID)
	}
	return ""
}

func (e polarSubscriptionEvent) metadataString(key string) string {
	if e.Metadata == nil {
		return ""
	}
	v, ok := e.Metadata[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func parsePolarTime(raw *string) *time.Time {
	if raw == nil {
		return nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return nil
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		u := ts.UTC()
		return &u
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		u := ts.UTC()
		return &u
	}
	return nil
}

// normalizePolarSubscriptionStatus maps Polar subscription statuses to the internal
// subscriptions.status domain enforced by the database schema.
func normalizePolarSubscriptionStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active":
		return "active"
	case "trialing":
		return "trialing"
	case "past_due":
		return "past_due"
	case "unpaid":
		return "unpaid"
	case "canceled", "incomplete_expired", "revoked":
		return "canceled"
	case "incomplete":
		return "incomplete"
	default:
		return "incomplete"
	}
}

func (b *BillingService) processPolarEvent(ctx context.Context, eventType string, rawData json.RawMessage, now time.Time) error {
	switch eventType {
	case "subscription.created", "subscription.updated", "subscription.active", "subscription.canceled", "subscription.revoked":
		var obj polarSubscriptionEvent
		if err := json.Unmarshal(rawData, &obj); err != nil {
			return err
		}

		subID := strings.TrimSpace(obj.ID)
		customerID := obj.customerID()
		productID := obj.productID()

		tenantID := obj.metadataString("tenant_id")
		if tenantID == "" && subID != "" {
			if prev, err := b.store.GetSubscriptionByStripeSub(ctx, subID); err == nil {
				tenantID = prev.TenantID
			}
		}
		if tenantID == "" && customerID != "" {
			if prev, err := b.store.GetSubscriptionByStripeCustomer(ctx, customerID); err == nil {
				tenantID = prev.TenantID
			}
		}
		if tenantID == "" {
			return errors.New("tenant_id not resolvable for polar subscription")
		}

		if customerID == "" || productID == "" {
			if prev, err := b.store.GetSubscriptionByTenant(ctx, tenantID); err == nil {
				if customerID == "" {
					customerID = prev.StripeCustomerID
				}
				if productID == "" {
					productID = prev.StripePriceID
				}
			}
		}

		rawStatus := strings.ToLower(strings.TrimSpace(obj.Status))
		switch eventType {
		case "subscription.revoked":
			rawStatus = "canceled"
		case "subscription.canceled":
			if rawStatus == "" || !obj.CancelAtPeriodEnd {
				rawStatus = "canceled"
			}
		case "subscription.active":
			if rawStatus == "" {
				rawStatus = "active"
			}
		}
		status := normalizePolarSubscriptionStatus(rawStatus)

		sub := Subscription{
			TenantID:             tenantID,
			StripeCustomerID:     customerID,
			StripeSubscriptionID: subID,
			StripePriceID:        productID,
			Status:               status,
			CurrentPeriodStart:   parsePolarTime(obj.CurrentPeriodStart),
			CurrentPeriodEnd:     parsePolarTime(obj.CurrentPeriodEnd),
			CancelAtPeriodEnd:    obj.CancelAtPeriodEnd,
			CreatedAt:            now,
			UpdatedAt:            now,
		}
		if err := b.store.UpsertSubscription(ctx, sub); err != nil {
			return err
		}

		switch status {
		case "active", "trialing":
			return b.store.UpdateTenantPlanStatus(ctx, tenantID, b.planForPrice(productID), "active", nil, now)
		case "canceled", "unpaid":
			return b.store.UpdateTenantPlanStatus(ctx, tenantID, "readonly", "readonly", nil, now)
		}
		return nil

	default:
		return nil
	}
}
