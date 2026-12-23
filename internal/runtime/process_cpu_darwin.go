//go:build darwin

package runtime

import (
	"sync"
	"syscall"
	"time"
)

type ProcessCPUSampler struct {
	mu sync.Mutex

	lastWall time.Time
	lastCPU  time.Duration
}

func NewProcessCPUSampler() *ProcessCPUSampler {
	cpu, _ := processCPUTime()

	return &ProcessCPUSampler{
		lastWall: time.Now(),
		lastCPU:  cpu,
	}
}

func (s *ProcessCPUSampler) Sample() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()

	cpu, ok := processCPUTime()
	if !ok {
		return 0
	}

	wallDelta := now.Sub(s.lastWall)
	cpuDelta := cpu - s.lastCPU

	s.lastWall = now
	s.lastCPU = cpu

	if wallDelta <= 0 || cpuDelta <= 0 {
		return 0
	}

	usage := float64(cpuDelta) / float64(wallDelta) * 100.0

	if usage < 0 {
		return 0
	}

	if usage > 100 {
		return 100
	}

	return usage
}

// processCPUTime reports the cumulative user plus system CPU time consumed by
// the current process. Darwin has no /proc, so the accounting comes from
// getrusage(2).
func processCPUTime() (time.Duration, bool) {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0, false
	}

	user := time.Duration(usage.Utime.Sec)*time.Second +
		time.Duration(usage.Utime.Usec)*time.Microsecond
	system := time.Duration(usage.Stime.Sec)*time.Second +
		time.Duration(usage.Stime.Usec)*time.Microsecond

	return user + system, true
}
