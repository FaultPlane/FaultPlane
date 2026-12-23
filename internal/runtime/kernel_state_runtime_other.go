//go:build !linux

package runtime

import "context"

// fallbackKernelStateRuntime is the inert kernel state runtime used wherever
// the eBPF and netlink enforcement path is unavailable.
type fallbackKernelStateRuntime struct{}

func newKernelStateRuntime(_ interface{}, _ interface{}, _ interface{}) KernelStateRuntime {
	return &fallbackKernelStateRuntime{}
}

func (r *fallbackKernelStateRuntime) Start(ctx context.Context) error {
	if ctx == nil {
		return context.Canceled
	}
	return ctx.Err()
}

func (r *fallbackKernelStateRuntime) Stop() {}

func (r *fallbackKernelStateRuntime) Recover(ctx context.Context, workflowID string) error {
	if ctx == nil {
		return context.Canceled
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	if workflowID == "" {
		return nil
	}

	return nil
}

func (r *fallbackKernelStateRuntime) State() string {
	return "unknown"
}

func (r *fallbackKernelStateRuntime) Stats() (uint64, uint64) {
	return 0, 0
}
