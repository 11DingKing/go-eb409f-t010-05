package domain

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync/atomic"
)

var counter uint64

// NewID generates a collision-resistant identifier with the given prefix.
// It combines a monotonic counter with random bytes so that IDs are unique
// even under concurrent generation.
func NewID(prefix string) string {
	n := atomic.AddUint64(&counter, 1)
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%012d_%s", prefix, n, hex.EncodeToString(b))
}
