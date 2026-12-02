package invoice

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Fingerprint — хэш содержимого документа: накладные, строки, водитель.
// Повторная выгрузка той же накладной из 1С меняет байты PDF, но не хэш;
// любое изменение строк меняет хэш. Часть ключа кэша заданий (SPEC.md, раздел 6).
func (d *Document) Fingerprint() string {
	b, err := json.Marshal(d)
	if err != nil {
		panic(err) // в Document только строки и конечные числа (number отвергает NaN и Inf)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
