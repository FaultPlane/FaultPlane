package storage

import (
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"
)

func TestCacheLineSlotSizeIsExactly64Bytes(t *testing.T) {
	size := unsafe.Sizeof(CacheLineSlot{})
	if size != 64 {
		t.Fatalf("CacheLineSlot must be exactly 64 bytes to match CPU cache lines, got %d", size)
	}
}

func TestBufferPoolCacheAlignment(t *testing.T) {
	for _, capacity := range []int{1, 2, 3, 7, 16, 64, 129} {
		pool := NewBufferPool(capacity)

		if !pool.VerifyCacheAlignment() {
			t.Errorf("capacity %d: slots must each start on a 64-byte boundary", capacity)
		}

		// Assert the absolute address of every slot, not its offset from
		// slot 0. Offsets are a multiple of 64 by construction, so checking
		// them can never fail and proves nothing.
		for i := range pool.slots {
			addr := uintptr(unsafe.Pointer(&pool.slots[i]))
			if addr%64 != 0 {
				t.Errorf("capacity %d: slot %d at 0x%X straddles two cache lines", capacity, i, addr)
			}
		}
	}
}

// The previous implementation compared slots against each other, which a
// fixed 64-byte stride makes unconditionally true. These assert that the
// replacement can actually report a misaligned layout.
func TestCacheLineAlignedRejectsMisalignedBase(t *testing.T) {
	const stride = uintptr(CacheLineSize)

	if !cacheLineAligned(0x1000, stride, 64) {
		t.Errorf("a 64-byte aligned base must be accepted")
	}

	for _, base := range []uintptr{0x1008, 0x1010, 0x1020, 0x1030, 0x103F} {
		if cacheLineAligned(base, stride, 64) {
			t.Errorf("base 0x%X is not on a cache-line boundary and must be rejected", base)
		}
	}
}

func TestCacheLineAlignedRejectsInvalidStride(t *testing.T) {
	if cacheLineAligned(0x1000, 0, 8) {
		t.Errorf("a zero stride must be rejected")
	}
	if cacheLineAligned(0x1000, CacheLineSize-8, 8) {
		t.Errorf("a stride shorter than a cache line packs slots onto shared lines and must be rejected")
	}
	if !cacheLineAligned(0x1000, CacheLineSize*2, 8) {
		t.Errorf("a stride of whole cache lines keeps slots on separate lines and must be accepted")
	}
}

func TestCacheLineAlignedEmptyPool(t *testing.T) {
	if !cacheLineAligned(0x1001, CacheLineSize, 0) {
		t.Errorf("an empty pool has no slots to misalign")
	}
}

func TestSnapshotReportsAbsoluteSlotAlignment(t *testing.T) {
	pool := NewBufferPool(8)
	snap := pool.Snapshot()

	for i, slot := range snap.Slots {
		addr := uintptr(unsafe.Pointer(&pool.slots[i]))
		if want := addr%64 == 0; slot.CacheLineAligned != want {
			t.Errorf("slot %d: CacheLineAligned = %v, want %v for address 0x%X",
				i, slot.CacheLineAligned, want, addr)
		}
	}
}

func TestBufferPoolAcquireAndRelease(t *testing.T) {
	pool := NewBufferPool(16)

	slot, err := pool.AcquireSlot("org-finance-01", 1)
	if err != nil {
		t.Fatalf("failed to acquire slot: %v", err)
	}

	if slot.Flags != SlotStatusActive {
		t.Errorf("expected slot to be active, got %d", slot.Flags)
	}

	if slot.DomainKey != 1 {
		t.Errorf("expected domain key 1, got %d", slot.DomainKey)
	}

	ok := pool.ReleaseSlot(slot.SlotID)
	if !ok {
		t.Fatalf("failed to release slot")
	}

	if slot.Flags != SlotStatusFree {
		t.Errorf("expected slot to be free, got %d", slot.Flags)
	}
}

func TestBufferPoolFencing(t *testing.T) {
	pool := NewBufferPool(8)

	slot, err := pool.AcquireSlot("org-defense-02", 2)
	if err != nil {
		t.Fatalf("failed to acquire slot: %v", err)
	}

	pool.FenceSlot(slot.SlotID)
	if slot.Flags != SlotStatusFenced {
		t.Errorf("expected slot to be fenced, got %d", slot.Flags)
	}

	snap := pool.Snapshot()
	if snap.FencedSlots != 1 {
		t.Errorf("expected 1 fenced slot in snapshot, got %d", snap.FencedSlots)
	}
}

func TestBufferPoolZeroAllocationHotPath(t *testing.T) {
	pool := NewBufferPool(64)

	// Pre-acquire
	slot, err := pool.AcquireSlot("org-benchmark-01", 1)
	if err != nil {
		t.Fatalf("failed to acquire: %v", err)
	}

	allocs := testing.AllocsPerRun(1000, func() {
		_ = pool.GetSlot(slot.SlotID)
	})

	if allocs > 0 {
		t.Errorf("hot-path slot retrieval must have 0 heap allocations, got %f", allocs)
	}
}

func TestBufferPoolConcurrentMultiTenant(t *testing.T) {
	pool := NewBufferPool(128)
	var wg sync.WaitGroup

	tenants := []string{"tenant-A", "tenant-B", "tenant-C", "tenant-D"}

	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			tenant := tenants[workerID%len(tenants)]
			domain := uint8((workerID % 4) + 1)

			slot, err := pool.AcquireSlot(tenant, domain)
			if err == nil {
				_ = pool.GetSlot(slot.SlotID)
				pool.ReleaseSlot(slot.SlotID)
			}
		}(i)
	}

	wg.Wait()

	snap := pool.Snapshot()
	if !snap.CacheAlignmentCongruent {
		t.Errorf("cache alignment must remain congruent under concurrency")
	}
}

func TestFencedSlotIsReclaimable(t *testing.T) {
	pool := NewBufferPool(2)

	slot, err := pool.AcquireSlot("org-defense-02", 2)
	if err != nil {
		t.Fatalf("failed to acquire slot: %v", err)
	}

	if !pool.FenceSlot(slot.SlotID) {
		t.Fatalf("expected an active slot to be fenceable")
	}

	if !pool.ReleaseSlot(slot.SlotID) {
		t.Fatalf("a fenced slot must be reclaimable, otherwise the pool shrinks permanently")
	}

	if got := atomic.LoadUint32(&slot.Flags); got != SlotStatusFree {
		t.Errorf("expected released slot to be free, got %d", got)
	}
}

func TestFenceReleaseCyclesDoNotExhaustPool(t *testing.T) {
	pool := NewBufferPool(4)

	for i := 0; i < 64; i++ {
		slot, err := pool.AcquireSlot("org-finance-01", 1)
		if err != nil {
			t.Fatalf("pool exhausted after %d fence/release cycles: %v", i, err)
		}
		pool.FenceSlot(slot.SlotID)
		if !pool.ReleaseSlot(slot.SlotID) {
			t.Fatalf("cycle %d: fenced slot %d could not be released", i, slot.SlotID)
		}
	}
}

func TestFenceSlotRejectsFreeSlot(t *testing.T) {
	pool := NewBufferPool(2)

	if pool.FenceSlot(0) {
		t.Errorf("a slot that was never acquired must not be fenceable")
	}
	if got := atomic.LoadUint32(&pool.slots[0].Flags); got != SlotStatusFree {
		t.Errorf("expected slot to remain free, got %d", got)
	}
}

func TestReleaseSlotClearsTenantIdentity(t *testing.T) {
	pool := NewBufferPool(1)

	slot, err := pool.AcquireSlot("org-health-gamma-03", 3)
	if err != nil {
		t.Fatalf("failed to acquire slot: %v", err)
	}
	if !pool.ReleaseSlot(slot.SlotID) {
		t.Fatalf("failed to release slot")
	}

	snap := pool.Snapshot()
	if snap.Slots[0].TenantID != "000000000000" {
		t.Errorf("released slot must not expose the previous tenant hash, got %q", snap.Slots[0].TenantID)
	}
	if snap.Slots[0].DomainKey != 0 {
		t.Errorf("released slot must not expose the previous domain key, got %d", snap.Slots[0].DomainKey)
	}
}

// Snapshot backs the /api/memory/matrix/stream SSE endpoint, which polls while
// slots are being acquired and released. Run with -race.
func TestSnapshotIsRaceFreeUnderConcurrentAcquire(t *testing.T) {
	pool := NewBufferPool(1) // single slot forces reuse of the same memory
	var wg sync.WaitGroup
	const iterations = 5000

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			_ = pool.Snapshot()
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			if slot, err := pool.AcquireSlot("tenant-rotating", uint8(i%255)); err == nil {
				pool.ReleaseSlot(slot.SlotID)
			}
		}
	}()

	wg.Wait()
}
