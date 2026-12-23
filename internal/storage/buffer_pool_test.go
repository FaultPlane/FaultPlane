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
	pool := NewBufferPool(64)

	if !pool.VerifyCacheAlignment() {
		t.Fatalf("BufferPool slots must all be separated across 64-byte structural boundaries")
	}

	baseAddr := uintptr(unsafe.Pointer(&pool.slots[0]))
	for i := 0; i < len(pool.slots); i++ {
		addr := uintptr(unsafe.Pointer(&pool.slots[i]))
		diff := addr - baseAddr
		if diff%64 != 0 {
			t.Errorf("Slot %d offset %d is not a multiple of 64 bytes", i, diff)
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
