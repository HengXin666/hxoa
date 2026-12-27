package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// mileFingerprint is watchFingerprint without tool calls: the same hash
// means a change only moved tool calls (HX-AIOA #23111).
func mileFingerprint(arr json.RawMessage) string {
	var msgs []map[string]any
	json.Unmarshal(arr, &msgs)
	h := sha256.New()
	for _, m := range msgs {
		n := 0
		if a, ok := m["media"].([]any); ok {
			n += len(a)
		}
		if a, ok := m["artifacts"].([]any); ok {
			n += len(a)
		}
		fmt.Fprintf(h, "%s\x1f%s\x1f%s\x1f%t\x1f%d\x1e", scalar(m["id"]), scalar(m["role"]), scalar(m["jobStatus"]), nonEmpty(m["error"]), n)
	}
	return hex.EncodeToString(h.Sum(nil))
}
