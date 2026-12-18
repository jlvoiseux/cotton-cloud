package aws

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
)

// NewID returns an EC2-style id: prefix-0 followed by 16 hex digits
// (vpc-0a1b2c3d4e5f60718).
func NewID(prefix string) string {
	b := make([]byte, 8)
	rand.Read(b)
	return prefix + "-0" + hex.EncodeToString(b)
}

// NewUniqueID returns an IAM-style unique id: prefix followed by 17
// upper-case characters (AROAXXXXXXXXXXXXXXXXX).
func NewUniqueID(prefix string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	b := make([]byte, 17)
	rand.Read(b)
	var sb strings.Builder
	sb.WriteString(prefix)
	for _, c := range b {
		sb.WriteByte(alphabet[int(c)%len(alphabet)])
	}
	return sb.String()
}
