// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"sort"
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
)

// PaddedAtomicCounter isolates a single uint64 atomic counter onto its own
// 64-byte hardware cache line so concurrent Layer 4 workers do not suffer false sharing.
type PaddedAtomicCounter struct {
	value atomic.Uint64
	_     [CacheLineSize - unsafe.Sizeof(atomic.Uint64{})]byte
}

// Compile-time guard ensuring each counter occupies exactly one 64-byte cache line.
var _ [CacheLineSize]byte = [unsafe.Sizeof(PaddedAtomicCounter{})]byte{}

func (c *PaddedAtomicCounter) casAdd(delta uint64) (newVal uint64, retries uint64) {
	if delta == 0 {
		return c.value.Load(), 0
	}
	for {
		cur := c.value.Load()
		if c.value.CompareAndSwap(cur, cur+delta) {
			return cur + delta, retries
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
	toolCallHops       PaddedAtomicCounter
	casPointerSwaps    PaddedAtomicCounter
	casContentionTries PaddedAtomicCounter

	policy atomic.Pointer[MeterPolicy]
	frame  atomic.Pointer[AggregateFrame]

	tenantMu sync.RWMutex
	tenants  map[string]*TenantCounters

	license *LicenseVerifier
	stripe  *StripeWebhookProcessor

	hwMu          sync.RWMutex
	hardwareTrack string
	hasAVX512     bool
}

// NewMeter creates a zero-initialized consumption meter backed by lock-free CAS counters.
func NewMeter(stripeWebhookSecret string) *Meter {
	m := &Meter{
		tenants:       make(map[string]*TenantCounters),
		license:       NewLicenseVerifier(),
		stripe:        NewStripeWebhookProcessor(stripeWebhookSecret),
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
			m.casPointerSwaps.casAdd(1)
			return *next
		}
		m.casContentionTries.casAdd(1)
	}
}

// ObserveWireHotPath records Layer 4 packet bytes and loop increments directly into
// padded lock-free CAS counters with zero heap allocations.
func (m *Meter) ObserveWireHotPath(ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops uint64) {
	if m == nil {
		return
	}
	var retries uint64
	if ingressBytes > 0 {
		_, r := m.ingestedBytes.casAdd(ingressBytes)
		retries += r
	}
	if egressBytes > 0 {
		_, r := m.egressBytes.casAdd(egressBytes)
		retries += r
	}
	if wirePackets > 0 {
		_, r := m.wirePackets.casAdd(wirePackets)
		retries += r
	}
	if inferenceLoops > 0 {
		_, r := m.inferenceLoops.casAdd(inferenceLoops)
		retries += r
	}
	if failureMaskedLoops > 0 {
		_, r := m.failureMaskedLoops.casAdd(failureMaskedLoops)
		retries += r
	}
	if toolCallHops > 0 {
		_, r := m.toolCallHops.casAdd(toolCallHops)
		retries += r
	}
	if retries > 0 {
		m.casContentionTries.casAdd(retries)
	}
}

// RegisterTenant ensures a tenant counter entry exists so subsequent hot-path recording allocates zero bytes.
func (m *Meter) RegisterTenant(tenantID string) *TenantCounters {
	if tenantID == "" {
		tenantID = "default-workspace"
	}
	m.tenantMu.RLock()
	entry, ok := m.tenants[tenantID]
	m.tenantMu.RUnlock()
	if ok {
		return entry
	}

	m.tenantMu.Lock()
	defer m.tenantMu.Unlock()
	if existing, found := m.tenants[tenantID]; found {
		return existing
	}
	entry = &TenantCounters{tenantID: tenantID}
	m.tenants[tenantID] = entry
	return entry
}

// ObserveTenantTraffic records volumetric data and failure-masked loops for a specific tenant.
// Pre-registered tenants incur zero heap allocations on the hot path.
func (m *Meter) ObserveTenantTraffic(tenantID string, ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops uint64) {
	if m == nil {
		return
	}
	m.ObserveWireHotPath(ingressBytes, egressBytes, wirePackets, inferenceLoops, failureMaskedLoops, toolCallHops)

	if tenantID == "" {
		return
	}
	entry := m.RegisterTenant(tenantID)
	if ingressBytes > 0 {
		entry.ingestedBytes.casAdd(ingressBytes)
	}
	if egressBytes > 0 {
		entry.egressBytes.casAdd(egressBytes)
	}
	if wirePackets > 0 {
		entry.wirePackets.casAdd(wirePackets)
	}
	if inferenceLoops > 0 {
		entry.inferenceLoops.casAdd(inferenceLoops)
	}
	if failureMaskedLoops > 0 {
		entry.failureMaskedLoops.casAdd(failureMaskedLoops)
	}
	if toolCallHops > 0 {
		entry.toolCallHops.casAdd(toolCallHops)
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
		entry.ingestedBytes.casAdd(ingressBytes)
	}
	if egressBytes > 0 {
		entry.egressBytes.casAdd(egressBytes)
	}
	if wirePackets > 0 {
		entry.wirePackets.casAdd(wirePackets)
	}
	if inferenceLoops > 0 {
		entry.inferenceLoops.casAdd(inferenceLoops)
	}
	if failureMaskedLoops > 0 {
		entry.failureMaskedLoops.casAdd(failureMaskedLoops)
	}
	if toolCallHops > 0 {
		entry.toolCallHops.casAdd(toolCallHops)
	}
}

// PublishAggregateFrame performs a lock-free CAS swap on the aggregate pointer frame so
// readers observe a coherent point-in-time snapshot of the Layer 4 counters.
func (m *Meter) PublishAggregateFrame(now time.Time) AggregateFrame {
	if m == nil {
		return AggregateFrame{}
	}
	for {
		cur := m.frame.Load()
		var seq uint64
		if cur != nil {
			seq = cur.Sequence + 1
		}
		next := &AggregateFrame{
			Sequence:           seq,
			IngestedBytes:      m.ingestedBytes.load(),
			EgressBytes:        m.egressBytes.load(),
			WirePackets:        m.wirePackets.load(),
			InferenceLoops:     m.inferenceLoops.load(),
			FailureMaskedLoops: m.failureMaskedLoops.load(),
			ToolCallHops:       m.toolCallHops.load(),
			ObservedAt:         now.UTC(),
		}
		if m.frame.CompareAndSwap(cur, next) {
			m.casPointerSwaps.casAdd(1)
			return *next
		}
		m.casContentionTries.casAdd(1)
	}
}

// AllowTraffic checks lock-free policy quota boundaries before executing user-space work.
func (m *Meter) AllowTraffic(proposedLoops uint64) (allowed bool, current uint64, limit uint64) {
	if m == nil {
		return true, 0, 0
	}
	p := m.Policy()
	cur := m.failureMaskedLoops.load()
	if !p.HardCapEnabled || p.QuotaLimitLoops == 0 {
		return true, cur, p.QuotaLimitLoops
	}
	if cur+proposedLoops > p.QuotaLimitLoops {
		return false, cur, p.QuotaLimitLoops
	}
	return true, cur, p.QuotaLimitLoops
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
