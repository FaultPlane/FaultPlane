// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	// CacheLineSize matches hardware L1/L2 cache-line alignment (64 bytes).
	CacheLineSize = 64

	// MeteredRateUSDPer1kLoops defines FaultPlane's flat consumption pricing:
	// $0.001 per 1,000 failure-masked inference loops.
	MeteredRateUSDPer1kLoops = 0.001

	// LoopsPerBillableUnit normalizes failure-masked loop counts into 1k billing units.
	LoopsPerBillableUnit = 1000

	// DefaultFreeIncludedLoops matches Free Core monthly included allowance.
	DefaultFreeIncludedLoops uint64 = 10_000

	// DefaultEnterpriseQuotaLoops is the default workspace ceiling before alerts/hard enforcement.
	DefaultEnterpriseQuotaLoops uint64 = 1_000_000

	// MaxDeltaPerOp bounds any single ingestion/reservation increment against uint64 overflow abuse.
	MaxDeltaPerOp uint64 = 1_000_000_000_000

	// MaxTrackedTenants caps distinct per-tenant counter allocations to prevent unbounded memory growth.
	MaxTrackedTenants = 256

	// tenantEvictionIdleWindow permits recycling inactive tenant slots when at capacity.
	tenantEvictionIdleWindow = 1 * time.Hour
)

// PaddedAtomicCounter isolates a single uint64 atomic counter onto its own
// 64-byte hardware cache line so concurrent Layer 4 workers do not suffer false sharing.
type PaddedAtomicCounter struct {
	value atomic.Uint64
	_     [CacheLineSize - unsafe.Sizeof(atomic.Uint64{})]byte
}

// Compile-time guard ensuring each counter occupies exactly one 64-byte cache line.
var _ [CacheLineSize]byte = [unsafe.Sizeof(PaddedAtomicCounter{})]byte{}

func (c *PaddedAtomicCounter) casAddSafe(delta uint64) (newVal uint64, retries uint64, ok bool) {
	if delta == 0 {
		return c.value.Load(), 0, true
	}
	for {
		cur := c.value.Load()
		if delta > math.MaxUint64-cur {
			return cur, retries, false
		}
		if c.value.CompareAndSwap(cur, cur+delta) {
			return cur + delta, retries, true
		}
		retries++
	}
}

func (c *PaddedAtomicCounter) casSubSafe(delta uint64) (newVal uint64, retries uint64) {
	if delta == 0 {
		return c.value.Load(), 0
	}
	for {
		cur := c.value.Load()
		var next uint64
		if cur > delta {
			next = cur - delta
		}
		if c.value.CompareAndSwap(cur, next) {
			return next, retries
		}
		retries++
	}
}

func (c *PaddedAtomicCounter) load() uint64 {
	return c.value.Load()
}

// MeterPolicy holds immutable billing & quota enforcement policy swapped atomically via CAS.
type MeterPolicy struct {
	PlanTier          string    `json:"plan_tier"`
	QuotaLimitLoops   uint64    `json:"quota_limit_loops"`
	HardCapEnabled    bool      `json:"hard_cap_enabled"`
	RateUSDPer1kLoops float64   `json:"rate_usd_per_1k_loops"`
	FreeIncludedLoops uint64    `json:"free_included_loops"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// AggregateFrame represents an immutable pointer-swapped volumetric summary frame.
type AggregateFrame struct {
	Sequence           uint64    `json:"sequence"`
	IngestedBytes      uint64    `json:"ingested_bytes"`
	EgressBytes        uint64    `json:"egress_bytes"`
	WirePackets        uint64    `json:"wire_packets"`
	InferenceLoops     uint64    `json:"inference_loops"`
	FailureMaskedLoops uint64    `json:"failure_masked_loops"`
	ToolCallHops       uint64    `json:"tool_call_hops"`
	ObservedAt         time.Time `json:"observed_at"`
}

// TenantCounters tracks per-tenant atomic volumetric consumption without holding locks on hot updates.
type TenantCounters struct {
	tenantID           string
	ingestedBytes      PaddedAtomicCounter
	egressBytes        PaddedAtomicCounter
	wirePackets        PaddedAtomicCounter
	inferenceLoops     PaddedAtomicCounter
	failureMaskedLoops PaddedAtomicCounter
	toolCallHops       PaddedAtomicCounter
	lastActivityUnix   atomic.Int64
}

// Meter aggregates Layer 4 sub-kernel data-plane consumption metrics via lock-free atomic CAS operations.
type Meter struct {
	ingestedBytes      PaddedAtomicCounter
	egressBytes        PaddedAtomicCounter
	wirePackets        PaddedAtomicCounter
	inferenceLoops     PaddedAtomicCounter
	failureMaskedLoops PaddedAtomicCounter
	quotaReservedTotal PaddedAtomicCounter
	toolCallHops       PaddedAtomicCounter
	casPointerSwaps    PaddedAtomicCounter
	casContentionTries PaddedAtomicCounter

	frameMu sync.RWMutex
	policy  atomic.Pointer[MeterPolicy]
	frame   atomic.Pointer[AggregateFrame]

	tenantMu sync.RWMutex
	tenants  map[string]*TenantCounters

	license *LicenseVerifier
	stripe  *StripeWebhookProcessor

	hwMu          sync.RWMutex
	hardwareTrack string
	hasAVX512     bool
}

// MeterConfig configures the billing meter, Stripe webhook verifier, and pinned vendor license key.
type MeterConfig struct {
	StripeWebhookSecret string
	LicensePublicKeyHex string
	RevokedLicenseIDs   string
}

// NewMeter creates a zero-initialized consumption meter without a pinned license public key.
func NewMeter(stripeWebhookSecret string) *Meter {
	return NewMeterWithConfig(MeterConfig{
		StripeWebhookSecret: stripeWebhookSecret,
	})
}

// NewMeterWithConfig creates a zero-initialized consumption meter with explicit Stripe and license issuer configuration.
func NewMeterWithConfig(cfg MeterConfig) *Meter {
	m := &Meter{
		tenants:       make(map[string]*TenantCounters),
		license:       NewLicenseVerifierWithConfig(cfg.LicensePublicKeyHex, cfg.RevokedLicenseIDs),
		stripe:        NewStripeWebhookProcessor(cfg.StripeWebhookSecret),
		hardwareTrack: "Unreported (Host CPU profile pending)",
	}

	now := time.Now().UTC()
	m.policy.Store(&MeterPolicy{
		PlanTier:          "FaultPlane Free Core",
		QuotaLimitLoops:   DefaultEnterpriseQuotaLoops,
		HardCapEnabled:    false,
		RateUSDPer1kLoops: MeteredRateUSDPer1kLoops,
		FreeIncludedLoops: DefaultFreeIncludedLoops,
		UpdatedAt:         now,
	})
	m.frame.Store(&AggregateFrame{
		Sequence:   0,
		ObservedAt: now,
	})

	return m
}

// SetHardwareProfile records actual CPU feature detection state from the gateway runtime.
func (m *Meter) SetHardwareProfile(track string, hasAVX512 bool) {
	if m == nil {
		return
	}
	m.hwMu.Lock()
	m.hardwareTrack = track
	m.hasAVX512 = hasAVX512
	m.hwMu.Unlock()
}

// Policy returns the current immutable billing policy loaded atomically.
func (m *Meter) Policy() MeterPolicy {
	if m == nil {
		return MeterPolicy{
			PlanTier:          "FaultPlane Free Core",
			QuotaLimitLoops:   DefaultEnterpriseQuotaLoops,
			RateUSDPer1kLoops: MeteredRateUSDPer1kLoops,
			FreeIncludedLoops: DefaultFreeIncludedLoops,
		}
	}
	p := m.policy.Load()
	if p == nil {
		return MeterPolicy{}
	}
	return *p
}

// UpdatePolicy atomically updates quota configuration via a lock-free CAS pointer loop.
func (m *Meter) UpdatePolicy(quotaLimitLoops uint64, hardCap bool, planTier string) MeterPolicy {
	now := time.Now().UTC()
	for {
		current := m.policy.Load()
		nextTier := planTier
		if nextTier == "" && current != nil {
			nextTier = current.PlanTier
		}
		if nextTier == "" {
			nextTier = "FaultPlane Free Core"
		}
		rate := MeteredRateUSDPer1kLoops
		freeLoops := DefaultFreeIncludedLoops
		if current != nil {
			rate = current.RateUSDPer1kLoops
			freeLoops = current.FreeIncludedLoops
		}
		next := &MeterPolicy{
			PlanTier:          nextTier,
			QuotaLimitLoops:   quotaLimitLoops,
			HardCapEnabled:    hardCap,
			RateUSDPer1kLoops: rate,
			FreeIncludedLoops: freeLoops,
			UpdatedAt:         now,
		}
		if m.policy.CompareAndSwap(current, next) {
			m.casPointerSwaps.casAddSafe(1)
			return *next
		}
		m.casContentionTries.casAddSafe(1)
	}
}

// DowngradeToFreeCore revokes enterprise license elevation while preserving stricter hard caps.
func (m *Meter) DowngradeToFreeCore() {
	if m == nil {
		return
	}
	cur := m.Policy()
	targetLimit := DefaultEnterpriseQuotaLoops
	if cur.HardCapEnabled && cur.QuotaLimitLoops > 0 && cur.QuotaLimitLoops < targetLimit {
		targetLimit = cur.QuotaLimitLoops
	}
	m.UpdatePolicy(targetLimit, cur.HardCapEnabled, "FaultPlane Free Core")
}

// ObserveWireHotPath records Layer 4 packet bytes and loop increments directly into
// padded lock-free CAS counters with zero heap allocations and uint64 overflow protection.
func (m *Meter) ObserveWireHotPath(ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops uint64) {
	if m == nil {
		return
	}
	m.frameMu.RLock()
	var retries uint64
	if ingressBytes > 0 {
		_, r, _ := m.ingestedBytes.casAddSafe(ingressBytes)
		retries += r
	}
	if egressBytes > 0 {
		_, r, _ := m.egressBytes.casAddSafe(egressBytes)
		retries += r
	}
	if wirePackets > 0 {
		_, r, _ := m.wirePackets.casAddSafe(wirePackets)
		retries += r
	}
	if inferenceLoops > 0 {
		_, r, _ := m.inferenceLoops.casAddSafe(inferenceLoops)
		retries += r
	}
	if failureMaskedLoops > 0 {
		_, r, ok := m.failureMaskedLoops.casAddSafe(failureMaskedLoops)
		retries += r
		if ok {
			_, r2, _ := m.quotaReservedTotal.casAddSafe(failureMaskedLoops)
			retries += r2
		}
	}
	if toolCallHops > 0 {
		_, r, _ := m.toolCallHops.casAddSafe(toolCallHops)
		retries += r
	}
	m.frameMu.RUnlock()
	if retries > 0 {
		m.casContentionTries.casAddSafe(retries)
	}
}

func (m *Meter) commitReservedWireHotPath(ingressBytes, egressBytes, wirePackets, inferenceLoops, reservedMaskedToCommit, toolCallHops uint64) {
	if m == nil {
		return
	}
	m.frameMu.RLock()
	var retries uint64
	if ingressBytes > 0 {
		_, r, _ := m.ingestedBytes.casAddSafe(ingressBytes)
		retries += r
	}
	if egressBytes > 0 {
		_, r, _ := m.egressBytes.casAddSafe(egressBytes)
		retries += r
	}
	if wirePackets > 0 {
		_, r, _ := m.wirePackets.casAddSafe(wirePackets)
		retries += r
	}
	if inferenceLoops > 0 {
		_, r, _ := m.inferenceLoops.casAddSafe(inferenceLoops)
		retries += r
	}
	if reservedMaskedToCommit > 0 {
		_, r, _ := m.failureMaskedLoops.casAddSafe(reservedMaskedToCommit)
		retries += r
	}
	if toolCallHops > 0 {
		_, r, _ := m.toolCallHops.casAddSafe(toolCallHops)
		retries += r
	}
	m.frameMu.RUnlock()
	if retries > 0 {
		m.casContentionTries.casAddSafe(retries)
	}
}

// NormalizeTenantID validates and normalizes caller/auth-supplied tenant identifiers
// to prevent cardinality abuse and CSV spreadsheet formula injection.
func NormalizeTenantID(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "default-workspace", true
	}
	if len(trimmed) > 64 {
		return "", false
	}
	first := trimmed[0]
	if first == '=' || first == '+' || first == '-' || first == '@' || first == '.' {
		return "", false
	}
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
		if isAlphaNum || ch == '.' || ch == '_' || ch == ':' || ch == '-' {
			continue
		}
		return "", false
	}
	return trimmed, true
}

func (m *Meter) pruneIdleTenantsLocked(nowNano int64) {
	cutoff := nowNano - int64(tenantEvictionIdleWindow)
	for id, tc := range m.tenants {
		if id == "default-workspace" {
			continue
		}
		last := tc.lastActivityUnix.Load()
		if last > 0 && last < cutoff {
			delete(m.tenants, id)
		}
	}
}

// RegisterTenantBounded ensures a tenant entry exists without exceeding MaxTrackedTenants.
// If at capacity and no idle entry can be evicted, it returns ("default-workspace", false).
func (m *Meter) RegisterTenantBounded(tenantID string) (*TenantCounters, bool) {
	if tenantID == "" {
		tenantID = "default-workspace"
	}
	m.tenantMu.RLock()
	entry, ok := m.tenants[tenantID]
	m.tenantMu.RUnlock()
	if ok {
		return entry, true
	}

	nowNano := time.Now().UTC().UnixNano()
	m.tenantMu.Lock()
	defer m.tenantMu.Unlock()
	if existing, found := m.tenants[tenantID]; found {
		return existing, true
	}
	if len(m.tenants) >= MaxTrackedTenants && tenantID != "default-workspace" {
		m.pruneIdleTenantsLocked(nowNano)
	}
	if len(m.tenants) >= MaxTrackedTenants && tenantID != "default-workspace" {
		fallback, ok := m.tenants["default-workspace"]
		if !ok {
			fallback = &TenantCounters{tenantID: "default-workspace"}
			fallback.lastActivityUnix.Store(nowNano)
			m.tenants["default-workspace"] = fallback
		}
		return fallback, false
	}
	entry = &TenantCounters{tenantID: tenantID}
	entry.lastActivityUnix.Store(nowNano)
	m.tenants[tenantID] = entry
	return entry, true
}

// RegisterTenant ensures a tenant counter entry exists within the bounded tenant map.
func (m *Meter) RegisterTenant(tenantID string) *TenantCounters {
	entry, _ := m.RegisterTenantBounded(tenantID)
	return entry
}

// ObserveTenantTraffic records volumetric data and failure-masked loops for a specific tenant.
// Pre-registered tenants incur zero heap allocations on the hot path.
func (m *Meter) ObserveTenantTraffic(tenantID string, ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops uint64) {
	if m == nil {
		return
	}
	m.ObserveWireHotPath(ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops)
	m.recordTenantOnly(tenantID, ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops)
}

// CommitReservedTenantTraffic commits previously reserved failure-masked loops along with byte/hop metrics.
func (m *Meter) CommitReservedTenantTraffic(tenantID string, ingressBytes, egressBytes, wirePackets, inferenceLoops, reservedMaskedToCommit, toolCallHops uint64) {
	if m == nil {
		return
	}
	m.commitReservedWireHotPath(ingressBytes, egressBytes, wirePackets, inferenceLoops, reservedMaskedToCommit, toolCallHops)
	m.recordTenantOnly(tenantID, ingressBytes, egressBytes, wirePackets, inferenceLoops, reservedMaskedToCommit, toolCallHops)
}

func (m *Meter) recordTenantOnly(tenantID string, ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops uint64) {
	if tenantID == "" {
		return
	}
	entry := m.RegisterTenant(tenantID)
	if entry == nil {
		return
	}
	if ingressBytes > 0 {
		entry.ingestedBytes.casAddSafe(ingressBytes)
	}
	if egressBytes > 0 {
		entry.egressBytes.casAddSafe(egressBytes)
	}
	if wirePackets > 0 {
		entry.wirePackets.casAddSafe(wirePackets)
	}
	if inferenceLoops > 0 {
		entry.inferenceLoops.casAddSafe(inferenceLoops)
	}
	if failureMaskedLoops > 0 {
		entry.failureMaskedLoops.casAddSafe(failureMaskedLoops)
	}
	if toolCallHops > 0 {
		entry.toolCallHops.casAddSafe(toolCallHops)
	}
	entry.lastActivityUnix.Store(time.Now().UTC().UnixNano())
}

// RecordTenantCounters increments already-registered tenant counters with zero allocations.
func RecordTenantCounters(entry *TenantCounters, m *Meter, ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops uint64) {
	if m != nil {
		m.ObserveWireHotPath(ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops)
	}
	if entry == nil {
		return
	}
	if ingressBytes > 0 {
		entry.ingestedBytes.casAddSafe(ingressBytes)
	}
	if egressBytes > 0 {
		entry.egressBytes.casAddSafe(egressBytes)
	}
	if wirePackets > 0 {
		entry.wirePackets.casAddSafe(wirePackets)
	}
	if inferenceLoops > 0 {
		entry.inferenceLoops.casAddSafe(inferenceLoops)
	}
	if failureMaskedLoops > 0 {
		entry.failureMaskedLoops.casAddSafe(failureMaskedLoops)
	}
	if toolCallHops > 0 {
		entry.toolCallHops.casAddSafe(toolCallHops)
	}
	entry.lastActivityUnix.Store(time.Now().UTC().UnixNano())
}

// PublishAggregateFrame coordinates a coherent point-in-time snapshot of all Layer 4 counters.
func (m *Meter) PublishAggregateFrame(now time.Time) AggregateFrame {
	if m == nil {
		return AggregateFrame{}
	}
	m.frameMu.Lock()
	ingested := m.ingestedBytes.load()
	egress := m.egressBytes.load()
	packets := m.wirePackets.load()
	loops := m.inferenceLoops.load()
	masked := m.failureMaskedLoops.load()
	hops := m.toolCallHops.load()
	m.frameMu.Unlock()

	for {
		cur := m.frame.Load()
		var seq uint64
		if cur != nil {
			seq = cur.Sequence + 1
		}
		next := &AggregateFrame{
			Sequence:           seq,
			IngestedBytes:      ingested,
			EgressBytes:        egress,
			WirePackets:        packets,
			InferenceLoops:     loops,
			FailureMaskedLoops: masked,
			ToolCallHops:       hops,
			ObservedAt:         now.UTC(),
		}
		if m.frame.CompareAndSwap(cur, next) {
			m.casPointerSwaps.casAddSafe(1)
			return *next
		}
		m.casContentionTries.casAddSafe(1)
	}
}

// AllowTraffic checks lock-free policy quota boundaries with overflow protection without reserving quota.
func (m *Meter) AllowTraffic(proposedLoops uint64) (allowed bool, current uint64, limit uint64) {
	if m == nil {
		return true, 0, 0
	}
	if m.license != nil {
		m.license.StatusAt(time.Now().UTC(), m)
	}
	p := m.Policy()
	cur := m.quotaReservedTotal.load()
	if committed := m.failureMaskedLoops.load(); committed > cur {
		cur = committed
	}
	if proposedLoops > MaxDeltaPerOp || proposedLoops > math.MaxUint64-cur {
		return false, cur, p.QuotaLimitLoops
	}
	if !p.HardCapEnabled {
		return true, cur, p.QuotaLimitLoops
	}
	if cur > p.QuotaLimitLoops || proposedLoops > p.QuotaLimitLoops-cur {
		return false, cur, p.QuotaLimitLoops
	}
	return true, cur, p.QuotaLimitLoops
}

// ReserveTraffic atomically checks hard-cap quota and reserves proposedLoops before work executes.
// Callers must commit realized loops via CommitReservedTenantTraffic and/or ReleaseReservedTraffic for unused headroom.
func (m *Meter) ReserveTraffic(proposedLoops uint64) (allowed bool, current uint64, limit uint64) {
	if m == nil {
		return true, 0, 0
	}
	if m.license != nil {
		m.license.StatusAt(time.Now().UTC(), m)
	}
	p := m.Policy()
	if proposedLoops > MaxDeltaPerOp {
		return false, m.quotaReservedTotal.load(), p.QuotaLimitLoops
	}
	for {
		cur := m.quotaReservedTotal.load()
		if proposedLoops > math.MaxUint64-cur {
			return false, cur, p.QuotaLimitLoops
		}
		if p.HardCapEnabled {
			if cur > p.QuotaLimitLoops || proposedLoops > p.QuotaLimitLoops-cur {
				return false, cur, p.QuotaLimitLoops
			}
		}
		if proposedLoops == 0 {
			return true, cur, p.QuotaLimitLoops
		}
		if m.quotaReservedTotal.value.CompareAndSwap(cur, cur+proposedLoops) {
			return true, cur + proposedLoops, p.QuotaLimitLoops
		}
		m.casContentionTries.casAddSafe(1)
	}
}

// ReleaseReservedTraffic returns unused pre-reserved loop headroom back to the pool atomically.
func (m *Meter) ReleaseReservedTraffic(unusedLoops uint64) {
	if m == nil || unusedLoops == 0 {
		return
	}
	_, retries := m.quotaReservedTotal.casSubSafe(unusedLoops)
	if retries > 0 {
		m.casContentionTries.casAddSafe(retries)
	}
}

// License returns the cryptographic license verifier attached to this meter.
func (m *Meter) License() *LicenseVerifier {
	if m == nil {
		return nil
	}
	return m.license
}

// Stripe returns the Stripe Elements webhook processor attached to this meter.
func (m *Meter) Stripe() *StripeWebhookProcessor {
	if m == nil {
		return nil
	}
	return m.stripe
}

func (m *Meter) snapshotTenants(ratePer1k float64) []TenantLedgerEntry {
	m.tenantMu.RLock()
	entries := make([]TenantLedgerEntry, 0, len(m.tenants))
	for _, tc := range m.tenants {
		masked := tc.failureMaskedLoops.load()
		grossUSD := CalculateMeteredUSD(masked, ratePer1k)
		lastNs := tc.lastActivityUnix.Load()
		var lastAt time.Time
		if lastNs > 0 {
			lastAt = time.Unix(0, lastNs).UTC()
		}
		entries = append(entries, TenantLedgerEntry{
			TenantID:           tc.tenantID,
			IngestedBytes:      tc.ingestedBytes.load(),
			EgressBytes:        tc.egressBytes.load(),
			WirePackets:        tc.wirePackets.load(),
			InferenceLoops:     tc.inferenceLoops.load(),
			FailureMaskedLoops: masked,
			ToolCallHops:       tc.toolCallHops.load(),
			GrossMeteredUSD:    grossUSD,
			LastActivityAt:     lastAt,
		})
	}
	m.tenantMu.RUnlock()

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].FailureMaskedLoops != entries[j].FailureMaskedLoops {
			return entries[i].FailureMaskedLoops > entries[j].FailureMaskedLoops
		}
		return entries[i].TenantID < entries[j].TenantID
	})
	return entries
}

// CalculateMeteredUSD computes consumption cost strictly at the flat rate per 1,000 failure-masked loops.
func CalculateMeteredUSD(failureMaskedLoops uint64, ratePer1k float64) float64 {
	if failureMaskedLoops == 0 || ratePer1k <= 0 {
		return 0
	}
	return (float64(failureMaskedLoops) / float64(LoopsPerBillableUnit)) * ratePer1k
}
