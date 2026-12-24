package response

import "regexp"

var engineReferenceFormat = regexp.MustCompile(`^ERR-[0-9a-f]{32}$`)

type engineFailure struct {
	error
	reference string
}

func (e *engineFailure) Unwrap() error { return e.error }

// engineReference is the Engine's reference that err itself carries, or "".
func engineReference(err error) string {
	if failure, ok := err.(*engineFailure); ok {
		return failure.reference
	}
	return ""
}

// WithEngineReference marks an operation error with the reference supplied by
// a typed Engine SDK failure. Call it in the trusted server adapter using the
// SDK's reference field. Request data and error text cannot establish origin.
// Return this error directly from the operation. A nil error stays nil, and
// a malformed reference leaves Call to issue its own failure receipt.
func WithEngineReference(err error, reference string) error {
	if err == nil {
		return nil
	}
	if !engineReferenceFormat.MatchString(reference) {
		reference = ""
	}
	return &engineFailure{error: err, reference: reference}
}
