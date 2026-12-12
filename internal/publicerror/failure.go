// Package publicerror keeps public error receipts independent of app and
// interface code. Only a trusted server reference crosses this boundary.
package publicerror

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
)

func NewID() string {
	var nonce [16]byte
	rand.Read(nonce[:])
	return "ERR-" + hex.EncodeToString(nonce[:])
}

func Marshal(id string) ([]byte, error) {
	type failure struct {
		Message string `json:"message"`
		ID      string `json:"error_id"`
	}
	return json.Marshal(struct {
		Error failure `json:"error"`
	}{failure{"Something went wrong. Contact an administrator with this reference.", id}})
}
