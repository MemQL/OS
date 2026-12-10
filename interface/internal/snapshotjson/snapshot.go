// Package snapshotjson handles read snapshots embedded in an operation result.
package snapshotjson

import (
	"encoding/json"
	"errors"
)

// Marshal expects a snapshot without its MarshalJSON method. A failed read
// invalidates the enclosing result before any retained data is encoded.
func Marshal(snapshot any, failure error) ([]byte, error) {
	if failure != nil {
		return nil, errors.New("read failed")
	}
	return json.Marshal(snapshot)
}
