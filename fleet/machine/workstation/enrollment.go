package workstation

import "time"

// Target binds requests to one image and a generation. Memory is measured
// locally and shown during approval. It is never a source of authority.
type Target struct {
	ID         string `json:"id"`
	Hostname   string `json:"hostname"`
	Platform   string `json:"platform"`
	Arch       string `json:"arch"`
	Generation int    `json:"generation"`
	BaseSHA256 string `json:"baseSHA256"`
	Memory     int    `json:"memory"`
}

func (b Bootstrap) Target(memoryGB int) Target {
	return Target{b.ID, b.Hostname, b.Platform, b.Arch, b.Generation, b.BaseSHA256, memoryGB}
}

type Preview struct {
	Hostname string   `json:"hostname"`
	Rebuild  bool     `json:"rebuild"`
	Storage  string   `json:"storage"`
	Backup   Backup   `json:"backup"`
	Tools    []string `json:"tools"`
}
type Ask struct {
	Target Target `json:"target"`
	Proof  string `json:"proof"`
}
type Challenge struct {
	Request string    `json:"request"`
	URL     string    `json:"url"`
	Number  string    `json:"number"`
	Asked   time.Time `json:"asked"`
	Expires time.Time `json:"expires"`
}

// Key is generated locally before approval. The server gets its digest in
// Ask and only accepts that very key on claim. Never log this request.
type Claim struct {
	Target  Target    `json:"target"`
	Request string    `json:"request"`
	Asked   time.Time `json:"asked"`
	Key     string    `json:"key"`
}
type Added struct {
	State    string `json:"state"`
	ID       string `json:"id,omitempty"`
	Hostname string `json:"hostname,omitempty"`
}

// RecoveryPoint identifies the old generation independently accepted by
// Fleet. Only the associated, authenticated machine can read its snapshot.
type RecoveryPoint struct {
	Snapshot   string `json:"snapshot"`
	Scope      string `json:"scope"`
	Generation int    `json:"generation"`
}
type Device struct {
	Paused     bool           `json:"paused"`
	Restore    *RecoveryPoint `json:"restore,omitempty"`
	ID         string         `json:"id"`
	Machine    string         `json:"machine"`
	Hostname   string         `json:"hostname"`
	Generation int            `json:"generation"`
	Epoch      int64          `json:"epoch"`
	Profile    Profile        `json:"profile"`
}
