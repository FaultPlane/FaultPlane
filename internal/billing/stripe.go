// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultStripeTolerance matches Stripe's recommended 5-minute webhook replay window.
	DefaultStripeTolerance = 5 * time.Minute

	// StripeMeterEventName identifies FaultPlane failure-masked inference loops in Stripe Billing Meters.
	StripeMeterEventName = "faultplane_failure_masked_loops"

	stripeDedupeRetention = 24 * time.Hour
	maxSeenStripeEvents   = 10_000
)

var (
	ErrStripeSecretNotConfigured = errors.New("stripe webhook signing secret is not configured")
	ErrStripeInvalidSignature    = errors.New("invalid Stripe-Signature header or HMAC digest")
	ErrStripeTimestampExpired    = errors.New("stripe webhook timestamp outside replay tolerance")
	ErrStripeInvalidPayload      = errors.New("invalid stripe webhook JSON payload")
)

// StripeWebhookRecord logs one signature-verified Stripe Elements or metered billing webhook delivery.
type StripeWebhookRecord struct {
	EventID      string    `json:"event_id"`
	EventType    string    `json:"event_type"`
	CustomerID   string    `json:"customer_id,omitempty"`
	AmountUSD    float64   `json:"amount_usd,omitempty"`
	NativeAmount float64   `json:"native_amount,omitempty"`
	Currency     string    `json:"currency,omitempty"`
	Livemode     bool      `json:"livemode"`
	Duplicate    bool      `json:"duplicate"`
	Status       string    `json:"status"`
	ReceivedAt   time.Time `json:"received_at"`
}

// StripeMeterEventPayload models the exact payload structure expected by Stripe Billing Meter Events API.
type StripeMeterEventPayload struct {
	EventName  string            `json:"event_name"`
	Identifier string            `json:"identifier"`
	Timestamp  int64             `json:"timestamp"`
	Payload    map[string]string `json:"payload"`
}

// StripeIntegrationSnapshot summarizes live Stripe Elements & Webhook configuration state.
type StripeIntegrationSnapshot struct {
	WebhookSecretConfigured bool                     `json:"webhook_secret_configured"`
	VerificationScheme      string                   `json:"verification_scheme"`
	ElementsMode            string                   `json:"elements_mode"`
	CustomerID              string                   `json:"customer_id,omitempty"`
	PaymentMethodStatus     string                   `json:"payment_method_status"`
	SubscriptionStatus      string                   `json:"subscription_status"`
	VerifiedWebhooksCount   int                      `json:"verified_webhooks_count"`
	LastSettledAmountUSD    float64                  `json:"last_settled_amount_usd"`
	RecentWebhooks          []StripeWebhookRecord    `json:"recent_webhooks"`
	NextMeterEvent          *StripeMeterEventPayload `json:"next_meter_event"`
}

type stripeWebhookEnvelope struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Data struct {
		Object struct {
			ID             string `json:"id"`
			Customer       string `json:"customer"`
			Subscription   string `json:"subscription"`
			Status         string `json:"status"`
			Currency       string `json:"currency"`
			Amount         int64  `json:"amount"`
			AmountReceived int64  `json:"amount_received"`
			AmountPaid     int64  `json:"amount_paid"`
		} `json:"object"`
	} `json:"data"`
	Livemode bool `json:"livemode"`
}

// StripeWebhookProcessor verifies Stripe-Signature HMAC-SHA256 headers and reconciles billing state.
type StripeWebhookProcessor struct {
	mu                    sync.RWMutex
	webhookSecret         string
	customerID            string
	paymentMethodStatus   string
	subscriptionStatus    string
	lastSettledAmountUSD  float64
	verifiedWebhooksCount int
	seenEventIDs          map[string]time.Time
	recentWebhooks        []StripeWebhookRecord
}

// NewStripeWebhookProcessor initializes a Stripe webhook verifier.
func NewStripeWebhookProcessor(webhookSecret string) *StripeWebhookProcessor {
	return &StripeWebhookProcessor{
		webhookSecret:       strings.TrimSpace(webhookSecret),
		paymentMethodStatus: "unattached",
		subscriptionStatus:  "free_core_unmetered",
		seenEventIDs:        make(map[string]time.Time),
		recentWebhooks:      make([]StripeWebhookRecord, 0, 20),
	}
}

// SetWebhookSecret updates the Stripe webhook signing secret (used safely in runtime config or tests).
func (p *StripeWebhookProcessor) SetWebhookSecret(secret string) {
	p.mu.Lock()
	p.webhookSecret = strings.TrimSpace(secret)
	p.mu.Unlock()
}

// VerifyStripeSignature validates the official Stripe `t=...,v1=...` HMAC-SHA256 header format.
func VerifyStripeSignature(
	payload []byte,
	sigHeader string,
	secret string,
	now time.Time,
	tolerance time.Duration,
) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return ErrStripeSecretNotConfigured
	}

	if strings.TrimSpace(sigHeader) == "" {
		return ErrStripeInvalidSignature
	}

	var timestampStr string
	var v1Signatures [][]byte

	parts := strings.Split(sigHeader, ",")
	for _, part := range parts {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.TrimSpace(kv[0])
		val := strings.TrimSpace(kv[1])
		switch key {
		case "t":
			timestampStr = val
		case "v1":
			decoded, err := hex.DecodeString(val)
			if err == nil && len(decoded) == sha256.Size {
				v1Signatures = append(v1Signatures, decoded)
			}
		}
	}

	if timestampStr == "" || len(v1Signatures) == 0 {
		return ErrStripeInvalidSignature
	}

	unixTS, err := strconv.ParseInt(timestampStr, 10, 64)
	if err != nil {
		return ErrStripeInvalidSignature
	}

	signedAt := time.Unix(unixTS, 0).UTC()
	if tolerance > 0 && math.Abs(now.UTC().Sub(signedAt).Seconds()) > tolerance.Seconds() {
		return ErrStripeTimestampExpired
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestampStr))
	mac.Write([]byte("."))
	mac.Write(payload)
	expectedMAC := mac.Sum(nil)

	for _, candidate := range v1Signatures {
		if hmac.Equal(expectedMAC, candidate) {
			return nil
		}
	}

	return ErrStripeInvalidSignature
}

// ComputeStripeSignature builds a valid Stripe-Signature header for verification/testing harnesses.
func ComputeStripeSignature(payload []byte, secret string, ts time.Time) string {
	timestampStr := strconv.FormatInt(ts.UTC().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestampStr))
	mac.Write([]byte("."))
	mac.Write(payload)
	return fmt.Sprintf("t=%s,v1=%s", timestampStr, hex.EncodeToString(mac.Sum(nil)))
}

// ProcessWebhook verifies the Stripe HMAC signature, deduplicates by event ID, and reconciles billing state.
func (p *StripeWebhookProcessor) ProcessWebhook(
	payload []byte,
	sigHeader string,
	secretOverride string,
	now time.Time,
	meter *Meter,
) (StripeWebhookRecord, error) {
	if p == nil {
		return StripeWebhookRecord{}, errors.New("stripe webhook processor is nil")
	}

	p.mu.RLock()
	secret := p.webhookSecret
	p.mu.RUnlock()
	if strings.TrimSpace(secretOverride) != "" {
		secret = strings.TrimSpace(secretOverride)
	}

	if err := VerifyStripeSignature(payload, sigHeader, secret, now, DefaultStripeTolerance); err != nil {
		return StripeWebhookRecord{}, err
	}

	var env stripeWebhookEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return StripeWebhookRecord{}, fmt.Errorf("%w: %w", ErrStripeInvalidPayload, err)
	}
	if strings.TrimSpace(env.ID) == "" || strings.TrimSpace(env.Type) == "" {
		return StripeWebhookRecord{}, fmt.Errorf("%w: missing event id or type", ErrStripeInvalidPayload)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	nowUTC := now.UTC()
	p.pruneSeenEventsLocked(nowUTC)

	if _, seen := p.seenEventIDs[env.ID]; seen {
		return StripeWebhookRecord{
			EventID:    env.ID,
			EventType:  env.Type,
			CustomerID: env.Data.Object.Customer,
			Livemode:   env.Livemode,
			Duplicate:  true,
			Status:     "DUPLICATE_IGNORED",
			ReceivedAt: nowUTC,
		}, nil
	}
	p.seenEventIDs[env.ID] = nowUTC

	if env.Data.Object.Customer != "" {
		p.customerID = env.Data.Object.Customer
	}

	minorUnits := env.Data.Object.AmountReceived
	if minorUnits == 0 {
		minorUnits = env.Data.Object.AmountPaid
	}
	if minorUnits == 0 {
		minorUnits = env.Data.Object.Amount
	}
	currency := strings.ToUpper(strings.TrimSpace(env.Data.Object.Currency))
	if currency == "" {
		currency = "USD"
	}
	nativeAmount := normalizeStripeCurrencyAmount(minorUnits, currency)
	var amountUSD float64
	if currency == "USD" {
		amountUSD = nativeAmount
	}

	recordStatus := "VERIFIED_PROCESSED"
	switch env.Type {
	case "setup_intent.succeeded":
		// Payment method saved via Stripe Elements only; do not activate subscription tier.
		p.paymentMethodStatus = "elements_attached_verified"
	case "payment_intent.succeeded":
		// Standalone charge confirms payment method receipt, not an active recurring subscription.
		p.paymentMethodStatus = "elements_attached_verified"
		if amountUSD > 0 {
			p.lastSettledAmountUSD = amountUSD
		}
	case "invoice.payment_succeeded":
		p.paymentMethodStatus = "elements_attached_verified"
		if amountUSD > 0 {
			p.lastSettledAmountUSD = amountUSD
		}
		if strings.TrimSpace(env.Data.Object.Subscription) != "" {
			p.subscriptionStatus = "metered_active"
			if meter != nil {
				cur := meter.Policy()
				meter.UpdatePolicy(cur.QuotaLimitLoops, cur.HardCapEnabled, "Shield™ Pro Metered")
			}
		}
	case "customer.subscription.created", "customer.subscription.updated":
		subStatus := strings.ToLower(strings.TrimSpace(env.Data.Object.Status))
		if subStatus == "" {
			subStatus = "metered_active"
		}
		p.subscriptionStatus = subStatus
		if meter != nil {
			cur := meter.Policy()
			switch subStatus {
			case "active", "metered_active", "trialing":
				meter.UpdatePolicy(cur.QuotaLimitLoops, cur.HardCapEnabled, "Shield™ Pro Metered")
			case "canceled", "unpaid", "incomplete_expired":
				meter.UpdatePolicy(DefaultFreeIncludedLoops, cur.HardCapEnabled, "FaultPlane Free Core")
			}
		}
	case "customer.subscription.deleted":
		p.subscriptionStatus = "canceled"
		if meter != nil {
			cur := meter.Policy()
			meter.UpdatePolicy(DefaultFreeIncludedLoops, cur.HardCapEnabled, "FaultPlane Free Core")
		}
	default:
		recordStatus = "VERIFIED_OBSERVED"
	}

	p.verifiedWebhooksCount++
	record := StripeWebhookRecord{
		EventID:      env.ID,
		EventType:    env.Type,
		CustomerID:   p.customerID,
		AmountUSD:    amountUSD,
		NativeAmount: nativeAmount,
		Currency:     currency,
		Livemode:     env.Livemode,
		Duplicate:    false,
		Status:       recordStatus,
		ReceivedAt:   nowUTC,
	}

	p.recentWebhooks = append([]StripeWebhookRecord{record}, p.recentWebhooks...)
	if len(p.recentWebhooks) > 20 {
		p.recentWebhooks = p.recentWebhooks[:20]
	}

	return record, nil
}

func (p *StripeWebhookProcessor) pruneSeenEventsLocked(now time.Time) {
	cutoff := now.Add(-stripeDedupeRetention)
	for id, seenAt := range p.seenEventIDs {
		if seenAt.Before(cutoff) {
			delete(p.seenEventIDs, id)
		}
	}
	if len(p.seenEventIDs) < maxSeenStripeEvents {
		return
	}
	type eventAge struct {
		id string
		ts time.Time
	}
	entries := make([]eventAge, 0, len(p.seenEventIDs))
	for id, ts := range p.seenEventIDs {
		entries = append(entries, eventAge{id: id, ts: ts})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].ts.Before(entries[j].ts)
	})
	excess := len(entries) - maxSeenStripeEvents + 1
	for i := 0; i < excess && i < len(entries); i++ {
		delete(p.seenEventIDs, entries[i].id)
	}
}

func normalizeStripeCurrencyAmount(minorUnits int64, currency string) float64 {
	if minorUnits == 0 {
		return 0
	}
	switch currency {
	case "BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "MGA", "PYG", "RWF", "UGX", "VND", "VUV", "XAF", "XOF", "XPF":
		return float64(minorUnits)
	case "BHD", "JOD", "KWD", "OMR", "TND":
		return float64(minorUnits) / 1000.0
	default:
		return float64(minorUnits) / 100.0
	}
}

// Snapshot returns Stripe Elements & webhook verification state alongside the next Billing Meter payload.
func (p *StripeWebhookProcessor) Snapshot(billableLoops uint64, now time.Time) StripeIntegrationSnapshot {
	if p == nil {
		return StripeIntegrationSnapshot{
			VerificationScheme:  "HMAC-SHA256 (Stripe-Signature t/v1)",
			ElementsMode:        "unconfigured",
			PaymentMethodStatus: "unattached",
			SubscriptionStatus:  "free_core_unmetered",
		}
	}

	p.mu.RLock()
	configured := p.webhookSecret != ""
	customerID := p.customerID
	pmStatus := p.paymentMethodStatus
	subStatus := p.subscriptionStatus
	lastAmt := p.lastSettledAmountUSD
	count := p.verifiedWebhooksCount
	recent := make([]StripeWebhookRecord, len(p.recentWebhooks))
	copy(recent, p.recentWebhooks)
	p.mu.RUnlock()

	elementsMode := "awaiting_stripe_secret"
	if configured {
		elementsMode = "hmac_verified_ready"
	}

	custDisplay := customerID
	if custDisplay == "" {
		custDisplay = "unassigned"
	}

	return StripeIntegrationSnapshot{
		WebhookSecretConfigured: configured,
		VerificationScheme:      "HMAC-SHA256 (Stripe-Signature t/v1)",
		ElementsMode:            elementsMode,
		CustomerID:              customerID,
		PaymentMethodStatus:     pmStatus,
		SubscriptionStatus:      subStatus,
		VerifiedWebhooksCount:   count,
		LastSettledAmountUSD:    lastAmt,
		RecentWebhooks:          recent,
		NextMeterEvent: &StripeMeterEventPayload{
			EventName:  StripeMeterEventName,
			Identifier: fmt.Sprintf("fp_meter_%d_%d", now.UTC().Unix(), billableLoops),
			Timestamp:  now.UTC().Unix(),
			Payload: map[string]string{
				"stripe_customer_id": custDisplay,
				"value":              strconv.FormatUint(billableLoops, 10),
			},
		},
	}
}
