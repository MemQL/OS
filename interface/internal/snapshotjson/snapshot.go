// Package snapshotjson handles read snapshots embedded in an operation result.
package snapshotjson

import (
	"encoding/json"
	"errors"
)

// Marshal expects a snapshot without its MarshalJSON method. The source
// withholds the enclosing result while a failed read awaits recovery.
func Marshal(snapshot any, withheld bool) ([]byte, error) {
	if withheld {
		return nil, errors.New("read failed")
	}
	return json.Marshal(snapshot)
}
