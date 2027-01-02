// Package retry computes bounded waits for safe network reads.
package retry

import (
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
)

// Delay treats Retry-After as a lower bound. Long pauses are reported to
// the caller rather than retried early while holding an import slot.
func Delay(base time.Duration, header string) time.Duration {
	if seconds, err := strconv.ParseUint(header, 10, 32); err == nil {
		base = max(base, time.Duration(seconds)*time.Second)
	} else if at, err := http.ParseTime(header); err == nil {
		base = max(base, time.Until(at))
	}
	if base <= 0 {
		return 0
	}
	if base >= 30*time.Second {
		return base
	}
	return base + rand.N(base/2+1)
}
