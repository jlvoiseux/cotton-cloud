package core

import (
	"crypto/rand"
	"fmt"
	"strings"
)

func GenerateID(prefix string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%08x", prefix, b)
}

func FormatURN(resType, id string) string {
	return fmt.Sprintf("urn:cotton:%s/%s", resType, id)
}

func ParseURN(urn string) (resType, id string, err error) {
	if !strings.HasPrefix(urn, "urn:cotton:") {
		return "", "", fmt.Errorf("invalid URN: %s", urn)
	}
	rest := strings.TrimPrefix(urn, "urn:cotton:")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid URN: %s", urn)
	}
	return parts[0], parts[1], nil
}
