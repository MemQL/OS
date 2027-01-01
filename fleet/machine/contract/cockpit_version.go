package contract

// CockpitVersion identifies the running Cockpit release independently of
// the Fleet wire protocol. Only authenticated work polls carry this header.
const (
	CockpitVersion       = "2.2.2"
	CockpitVersionHeader = "X-MemQL-Cockpit-Version"
)
