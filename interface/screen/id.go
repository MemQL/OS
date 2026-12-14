package screen

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// ID names a version: the lower-case hex SHA-256 of the arrangement as JSON.
// It names one version only when the arrangement is in normal form.
func (a Arrangement) ID() string {
	data, err := json.Marshal(a)
	if err != nil {
		panic(err) // the types here always marshal
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
