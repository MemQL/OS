package packages

const (
	DefaultMaxSourceBytes int64 = 500 << 20
	DefaultMaxFileBytes   int64 = 25 << 20
	DefaultMaxFileCount         = 20000
)

// Limits bounds the file count and sizes of assets declared by a deployable.
// Nonpositive fields use the corresponding default.
type Limits struct {
	MaxSourceBytes int64
	MaxFileBytes   int64
	MaxFileCount   int
}

func (l Limits) normalized() Limits {
	if l.MaxSourceBytes <= 0 {
		l.MaxSourceBytes = DefaultMaxSourceBytes
	}
	if l.MaxFileBytes <= 0 {
		l.MaxFileBytes = DefaultMaxFileBytes
	}
	if l.MaxFileCount <= 0 {
		l.MaxFileCount = DefaultMaxFileCount
	}
	return l
}
