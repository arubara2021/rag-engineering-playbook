// Package ids mints opaque, prefixed identifiers for request-scoped objects.
package ids

import (
	"crypto/rand"
	"encoding/hex"
)

func New(prefix string, bytesLen int) string {
	if bytesLen <= 0 {
		bytesLen = 8
	}
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(buf)
}
