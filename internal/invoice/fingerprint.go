package invoice

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Fingerprint hashes the document content: invoices, rows, driver.
// Re-exporting the same invoice from 1C changes the PDF bytes but not the hash;
// any change in the rows changes it. Part of the job cache key (SPEC.md, section 6).
func (d *Document) Fingerprint() string {
	b, err := json.Marshal(d)
	if err != nil {
		panic(err) // Document holds only strings and finite numbers (number rejects NaN and Inf)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
