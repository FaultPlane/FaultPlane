// SPDX-License-Identifier: Apache-2.0

package billing

import "sync/atomic"

func atomicAddZero(addr *uint64) uint64 {
	return atomic.LoadUint64(addr)
}
