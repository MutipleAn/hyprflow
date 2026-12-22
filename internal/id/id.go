package id

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// New generates a sortable, collision-resistant prefixed identifier (e.g. wf_6767a1b2_9f3c1a).
func New(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	ts := time.Now().UnixMilli() & 0xFFFFFFFF
	return fmt.Sprintf("%s_%08x%s", prefix, ts, hex.EncodeToString(b[:]))
}

// Token generates a high-entropy fencing token for run attempt validation.
func Token() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "tok_" + hex.EncodeToString(b[:])
}
