//go:build !linux && !windows && !darwin

package runtime

// ProcessCPUSampler is an inert sampler for platforms without a supported
// process CPU accounting source. Sample always reports zero usage.
type ProcessCPUSampler struct{}

func NewProcessCPUSampler() *ProcessCPUSampler {
	return &ProcessCPUSampler{}
}

func (s *ProcessCPUSampler) Sample() float64 {
	return 0
}
