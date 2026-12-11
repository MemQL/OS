// Package snapshotjson handles read snapshots embedded in an operation result.
package snapshotjson

import (
	"encoding/json"
	"errors"

	"github.com/MemQL/OS/interface/access"
)

// Marshal withholds failed reads and checks the originating scope again
// after encoding. A value's marshaler may outlast its caller's access.
func Marshal(snapshot any, withheld bool, scope *access.Scope) ([]byte, error) {
	if withheld || (scope != nil && !scope.Valid()) {
		return nil, errors.New("read failed")
	}
	data, err := json.Marshal(snapshot)
	if scope != nil && !scope.Valid() {
		return nil, errors.New("read failed")
	}
	return data, err
}
