//go:build !linux

package kernel

// Loader is a no-op on every platform without eBPF support.
// FaultPlane's real eBPF loader is implemented in loader_linux.go.
type Loader struct {
	loaded bool
}

func NewLoader() *Loader {
	return &Loader{}
}

func (l *Loader) Load(objectPath string) error {
	return nil
}

func (l *Loader) Loaded() bool {
	return l.loaded
}

func (l *Loader) Close() error {
	l.loaded = false
	return nil
}
