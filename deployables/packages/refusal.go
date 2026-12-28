package packages

import (
	"errors"
	"fmt"
)

// ErrUnbuildable says that it is the version itself that cannot be built. To build it once more
// changes nothing.
var ErrUnbuildable = errors.New("this version cannot be built")

const (
	CodeManifestMissing       = "package_manifest_missing"
	CodeManifestInvalid       = "package_manifest_invalid"
	CodeDeployablePathMissing = "deployable_path_missing"
	CodeDeployableKindUnknown = "deployable_kind_unknown"
	CodeSourceTooLarge        = "source_too_large"
)

// Refusal identifies a problem with the package or one of its deployables.
// Detail is the diagnostic for the caller performing the offline analysis.
type Refusal struct {
	Code   string
	Detail string
	Scope  string
}

func (r *Refusal) Error() string {
	if r.Scope == "" {
		return fmt.Sprintf("%s: %s", r.Code, r.Detail)
	}
	return fmt.Sprintf("%s (%s): %s", r.Code, r.Scope, r.Detail)
}

func refuse(code, format string, args ...any) *Refusal {
	return refuseScoped(code, "", format, args...)
}

func refuseScoped(code, scope, format string, args ...any) *Refusal {
	return &Refusal{Code: code, Scope: scope, Detail: fmt.Sprintf(format, args...)}
}

// RefusalCode returns the code of an analysis refusal, or the empty string.
func RefusalCode(err error) string {
	if r, ok := err.(*Refusal); ok {
		return r.Code
	}
	return ""
}
