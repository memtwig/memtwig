package cloud

import (
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"sync"
)

// Staging-only Stripe stub (MEMTWIG_CLOUD_BILLING_STUB=true). Checkout and portal are
// local pages; every state change is applied through processStripeEvent with the same
// event types Stripe sends, and the "live" subscription read (getStripeSubscription)
// answers from this in-memory table. So trial, read-only and R3 logic run unchanged,
// with zero calls to Stripe. Refused on production hosts (ValidateStubHosts).

const (
	stubCheckoutPath = "/billing/stub/checkout"
	stubPortalPath   = "/billing/stub/portal"
)

const (
	stubPricePersonalMonthly = "price_stub_personal_monthly"
	stubPricePersonalAnnual  = "price_stub_personal_annual"
	stubPricePro             = "price_stub_pro"
)

type billingStub struct {
	mu   sync.Mutex
	subs map[string]StripeSubscriptionSnapshot
}

func (b *BillingService) enableStub() {
	b.stub = &billingStub{subs: make(map[string]StripeSubscriptionSnapshot)}
	b.defaultPricePersonal = nonEmpty(b.defaultPricePersonal, stubPricePersonalMonthly)
	b.pricePersonalAnnual = nonEmpty(b.pricePersonalAnnual, stubPricePersonalAnnual)
	b.pricePro = nonEmpty(b.pricePro, stubPricePro)
}

// StubEnabled reports whether the Stripe stub replaces real Stripe calls.
func (b *BillingService) StubEnabled() bool { return b != nil && b.stub != nil }

func (st *billingStub) get(subID string) (StripeSubscriptionSnapshot, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	snap, ok := st.subs[subID]
	if !ok {
		return StripeSubscriptionSnapshot{}, ErrNotFound
	}
	return snap, nil
}

func (st *billingStub) put(snap StripeSubscriptionSnapshot) {
	st.mu.Lock()
	st.subs[snap.ID] = snap
	st.mu.Unlock()
}

var stubBillingTmpl = template.Must(template.New("stub-billing").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Simulated billing - Memtwig Cloud staging</title>
` + authPageStyle + `
</head>
<body>
` + authPageHeader + `
  <section class="box box-wide">
    <div class="banner"><strong>Staging stub</strong>: simulated payment, no money moves and Stripe is not called.</div>
    {{if .Checkout}}
    <h1 style="margin-top:20px">Simulated checkout</h1>
    <div class="details">
      <div class="detail-row">
        <span class="detail-label">Price</span>
        <span class="detail-val"><code>{{.Price}}</code></span>
      </div>
    </div>
    <form method="POST" action="` + stubCheckoutPath + `">
      <input type="hidden" name="price" value="{{.Price}}">
      <button type="submit" class="primary">Pay (simulated)</button>
    </form>
    {{else}}
    <h1 style="margin-top:20px">Simulated billing portal</h1>
    <div class="details">
      <div class="detail-row">
        <span class="detail-label">Subscription</span>
        <span class="detail-val"><code>{{.SubID}}</code></span>
      </div>
      <div class="detail-row">
        <span class="detail-label">Status</span>
        <span class="detail-val">{{.Status}}</span>
      </div>
    </div>
    <form method="POST" action="` + stubPortalPath + `">
      <div class="actions">
        <button type="submit" name="action" value="cancel" class="secondary">Cancel subscription</button>
        <button type="submit" name="action" value="unpaid" class="secondary">Simulate failed payments (unpaid)</button>
      </div>
    </form>
    {{end}}
  </section>
` + authPageFooter + `
</body>
</html>`))

func writeStubPage(w http.ResponseWriter, data map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	_ = stubBillingTmpl.Execute(w, data)
}

func (b *BillingService) stubAuth(w http.ResponseWriter, r *http.Request) (User, Tenant, bool) {
	if b.stub == nil || b.sessions == nil {
		http.NotFound(w, r)
		return User{}, Tenant{}, false
	}
	if r.Method == http.MethodPost && !b.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return User{}, Tenant{}, false
	}
	u, t, _, err := b.sessions.AuthenticateRequest(r)
	if err != nil {
		if r.Method == http.MethodGet {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		} else {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		}
		return User{}, Tenant{}, false
	}
	return u, t, true
}

// allowedStubPrice accepts only the server-configured price ids (same rule as Ugo A1).
func (b *BillingService) allowedStubPrice(price string) bool {
	return price != "" && (price == b.defaultPricePersonal || price == b.pricePersonalAnnual || price == b.pricePro)
}

// HandleStubCheckout serves GET (confirmation page) and POST (simulated payment) on
// /billing/stub/checkout.
func (b *BillingService) HandleStubCheckout(w http.ResponseWriter, r *http.Request) {
	u, t, ok := b.stubAuth(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		price := r.URL.Query().Get("price")
		if !b.allowedStubPrice(price) {
			writeJSONError(w, http.StatusBadRequest, "invalid_plan")
			return
		}
		writeStubPage(w, map[string]any{"Checkout": true, "Price": price})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
		price := r.PostFormValue("price")
		if !b.allowedStubPrice(price) {
			writeJSONError(w, http.StatusBadRequest, "invalid_plan")
			return
		}
		existing, subErr := b.store.GetSubscriptionByTenant(r.Context(), t.ID)
		if subErr == nil && existing.StripeSubscriptionID != "" && subscriptionBlocksCheckout(existing.Status) {
			writeJSONError(w, http.StatusConflict, "subscription_already_active")
			return
		}
		customer := "cus_stub_" + t.ID
		if subErr == nil && existing.StripeCustomerID != "" {
			customer = existing.StripeCustomerID
		}
		now := b.now().UTC()
		snap := StripeSubscriptionSnapshot{
			ID: randomID("sub_stub"), Customer: customer, Status: "active",
			CurrentPeriodStart: now.Unix(), CurrentPeriodEnd: now.AddDate(0, 1, 0).Unix(),
			Metadata: map[string]string{"tenant_id": t.ID, "user_id": u.ID},
		}
		items, _ := json.Marshal(map[string]any{"data": []any{map[string]any{"price": map[string]string{"id": price}}}})
		_ = json.Unmarshal(items, &snap.Items)
		b.stub.put(snap)
		obj, _ := json.Marshal(map[string]any{
			"client_reference_id": t.ID, "customer": customer, "subscription": snap.ID,
			"payment_status": "paid", "metadata": snap.Metadata,
		})
		if err := b.processStripeEvent(r.Context(), "checkout.session.completed", obj, now); err != nil {
			log.Printf("[cloud-stub-billing] checkout tenant=%s: %v", t.ID, err)
			writeJSONError(w, http.StatusInternalServerError, "stub_checkout_failed")
			return
		}
		log.Printf("[cloud-stub-billing] simulated checkout tenant=%s sub=%s price=%s", t.ID, snap.ID, price)
		http.Redirect(w, r, b.successURL, http.StatusSeeOther)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

// HandleStubPortal serves GET (status page) and POST action=cancel|unpaid on
// /billing/stub/portal.
func (b *BillingService) HandleStubPortal(w http.ResponseWriter, r *http.Request) {
	_, t, ok := b.stubAuth(w, r)
	if !ok {
		return
	}
	sub, err := b.store.GetSubscriptionByTenant(r.Context(), t.ID)
	if err != nil || sub.StripeSubscriptionID == "" {
		writeJSONError(w, http.StatusNotFound, "no_stripe_customer")
		return
	}
	snap, err := b.stub.get(sub.StripeSubscriptionID)
	if err != nil {
		// Process restarted: rebuild the simulated "live" object from the stored row.
		snap = StripeSubscriptionSnapshot{ID: sub.StripeSubscriptionID, Customer: sub.StripeCustomerID,
			Status: sub.Status, Metadata: map[string]string{"tenant_id": t.ID}}
		b.stub.put(snap)
	}
	switch r.Method {
	case http.MethodGet:
		writeStubPage(w, map[string]any{"Checkout": false, "SubID": snap.ID, "Status": snap.Status})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
		now := b.now().UTC()
		var eventType string
		var obj []byte
		switch r.PostFormValue("action") {
		case "cancel":
			snap.Status = "canceled"
			eventType = "customer.subscription.deleted"
			obj, _ = json.Marshal(snap)
		case "unpaid":
			snap.Status = "unpaid"
			eventType = "invoice.payment_failed"
			obj, _ = json.Marshal(map[string]any{"customer": snap.Customer, "subscription": snap.ID, "attempt_count": 4})
		default:
			writeJSONError(w, http.StatusBadRequest, "invalid_action")
			return
		}
		b.stub.put(snap)
		if err := b.processStripeEvent(r.Context(), eventType, obj, now); err != nil {
			log.Printf("[cloud-stub-billing] %s tenant=%s: %v", eventType, t.ID, err)
			writeJSONError(w, http.StatusInternalServerError, "stub_portal_failed")
			return
		}
		log.Printf("[cloud-stub-billing] simulated %s tenant=%s sub=%s", eventType, t.ID, snap.ID)
		http.Redirect(w, r, b.portalReturnURL, http.StatusSeeOther)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}
