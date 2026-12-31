package fleet

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
	"github.com/MemQL/OS/fleet/queue"
)

const downloadPrefix = "/fleet/v1/workstation/download/"
const linkLife = 15 * time.Minute

type workstationRelease struct {
	origin, release, path, sha string
	offset, size               int64
	signer                     ed25519.PrivateKey
	verifier                   ed25519.PublicKey
	stat                       os.FileInfo
	hashing, serving           chan struct{}
}
type wsDownload struct {
	URL       string    `json:"url"`
	Filename  string    `json:"filename"`
	Version   string    `json:"version"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// A release is opt-in. Its immutable file and signing identity must be the
// same on nodes issuing and serving downloads. The seed arrives through an
// inherited descriptor, never a config file, command line or URL.
func configureRelease(origin string) (*workstationRelease, error) {
	path := os.Getenv("MEMQL_WORKSTATION_IMAGE")
	if path == "" {
		return nil, nil
	}
	fd, err := strconv.Atoi(os.Getenv("MEMQL_WORKSTATION_SIGNER_FD"))
	if err != nil || fd < 3 {
		return nil, ws.ErrMedia
	}
	pipe := os.NewFile(uintptr(fd), "workstation signer")
	if pipe == nil {
		return nil, ws.ErrMedia
	}
	defer pipe.Close()
	return configuredImage(origin, pipe)
}

// Only an image built with the private operator wizard can be issued.
// The deployment pins the whole image digest independently of this local
// inventory. Unfinished backend test images deliberately lack the wizard.
func configuredImage(origin string, pipe *os.File) (*workstationRelease, error) {
	path := os.Getenv("MEMQL_WORKSTATION_IMAGE")
	offset, err := strconv.ParseInt(os.Getenv("MEMQL_WORKSTATION_OFFSET"), 10, 64)
	if err != nil || !strings.HasSuffix(path, ".iso") {
		return nil, ws.ErrMedia
	}
	manifest, err := os.Open(strings.TrimSuffix(path, ".iso") + ".json")
	if err != nil {
		return nil, ws.ErrMedia
	}
	defer manifest.Close()
	raw, err := io.ReadAll(io.LimitReader(manifest, 16385))
	var inventory struct {
		Version  string            `json:"version"`
		Platform string            `json:"platform"`
		Arch     string            `json:"arch"`
		SHA256   string            `json:"sha256"`
		Stock    string            `json:"stockSha256"`
		Key      string            `json:"publicKey"`
		Size     int64             `json:"size"`
		Offset   int64             `json:"offset"`
		Slot     int               `json:"slotSize"`
		GUID     string            `json:"diskGuid"`
		Wizard   bool              `json:"wizard"`
		Boot     []string          `json:"boot"`
		Files    map[string]string `json:"files"`
	}
	if err != nil || !ws.Strict(raw, &inventory) || inventory.Platform != "linux" || inventory.Arch != "x64" || !inventory.Wizard || inventory.Slot != ws.SlotSize || inventory.Offset != offset ||
		inventory.Version != os.Getenv("MEMQL_WORKSTATION_VERSION") || inventory.SHA256 != os.Getenv("MEMQL_WORKSTATION_SHA256") || inventory.Key != os.Getenv("MEMQL_WORKSTATION_PUBLIC_KEY") {
		return nil, ws.ErrMedia
	}
	if h, err := hex.DecodeString(inventory.Files["./memql/memql-wizard"]); err != nil || len(h) != 32 {
		return nil, ws.ErrMedia
	}
	stat, err := pipe.Stat()
	if err != nil || stat.Mode()&os.ModeNamedPipe == 0 {
		return nil, ws.ErrMedia
	}
	var seed [ed25519.SeedSize]byte
	defer clear(seed[:])
	if _, err = io.ReadFull(pipe, seed[:]); err != nil {
		return nil, ws.ErrMedia
	}
	signer := ed25519.NewKeyFromSeed(seed[:])
	expected, err := base64.StdEncoding.DecodeString(os.Getenv("MEMQL_WORKSTATION_PUBLIC_KEY"))
	if err != nil || subtle.ConstantTimeCompare(expected, signer.Public().(ed25519.PublicKey)) != 1 {
		return nil, ws.ErrMedia
	}
	m, err := openRelease(origin, os.Getenv("MEMQL_WORKSTATION_VERSION"), path, os.Getenv("MEMQL_WORKSTATION_SHA256"), offset, signer)
	if err != nil {
		return nil, err
	}
	if inventory.Size != m.size {
		return nil, ws.ErrMedia
	}
	if val := os.Getenv("MEMQL_WORKSTATION_BACKUP_PUBLIC_KEY"); val != "" {
		key, err := base64.StdEncoding.DecodeString(val)
		if err != nil || len(key) != ed25519.PublicKeySize || subtle.ConstantTimeCompare(key, expected) == 1 {
			return nil, ws.ErrMedia
		}
		m.verifier = key
	}
	return m, nil
}

func openRelease(origin, version, path, sha string, offset int64, signer ed25519.PrivateKey) (*workstationRelease, error) {
	if !ws.Origin(origin) || len(signer) != ed25519.PrivateKeySize || !ws.ReleaseName(version) {
		return nil, ws.ErrMedia
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ws.ErrMedia
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !ws.CheckBase(f, st.Size(), offset, sha) {
		return nil, ws.ErrMedia
	}
	return &workstationRelease{origin: origin, release: version, path: path, sha: sha, offset: offset, size: st.Size(), signer: signer, stat: st, hashing: make(chan struct{}, 2), serving: make(chan struct{}, 8)}, nil
}

func (m *workstationRelease) bootstrap(r *wsRow) ws.Bootstrap {
	return ws.Bootstrap{Version: 1, Origin: m.origin, ID: r.ID, Generation: r.Generation, Platform: r.Platform, Arch: r.Arch, Hostname: r.Hostname, ProfileID: r.ProfileID, Revision: r.Revision, Network: r.profile.Network, Release: m.release, ExpiresAt: r.ExpiresAt, BaseSHA256: m.sha, Size: m.size, Offset: m.offset}
}

func (m *workstationRelease) stream(r *wsRow) (*os.File, *io.SectionReader, error) {
	slot, err := ws.Sign(m.bootstrap(r), m.signer)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(m.path)
	if err != nil {
		return nil, nil, ws.ErrMedia
	}
	st, err := f.Stat()
	if err != nil || !os.SameFile(st, m.stat) || st.Size() != m.size || !st.ModTime().Equal(m.stat.ModTime()) {
		f.Close()
		return nil, nil, ws.ErrMedia
	}
	view, err := ws.Overlay(f, m.size, m.offset, slot)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, view, nil
}

func (p *provider) prepareDownload(ctx context.Context, a queue.Actor, r *wsRow) (wsResult, error) {
	m := p.media
	select {
	case m.hashing <- struct{}{}:
		defer func() { <-m.hashing }()
	default:
		return wsProblem("busy"), nil
	}
	f, view, err := m.stream(r)
	if err != nil {
		return wsResult{}, unavailable
	}
	defer f.Close()
	sum, err := ws.SHA256(view, m.size)
	if err != nil {
		return wsResult{}, unavailable
	}
	// Only the digest of the ephemeral file handle is persisted. Neither the
	// handle nor its file can be used to approve or authenticate a machine.
	ticket := token(32)
	var result wsResult
	err = p.open(ctx, a, queue.Machines, func(s *session) error {
		fresh, err := s.ownWorkstation(ctx, a, r.ID)
		if err != nil {
			return err
		}
		if fresh == nil || fresh.Generation != r.Generation || !s.allowMedia(a, fresh, m) || m.bootstrap(fresh) != m.bootstrap(r) {
			result = wsProblem("notPending")
			return nil
		}
		until := s.now.Add(linkLife)
		if until.After(r.ExpiresAt) {
			until = r.ExpiresAt
		}
		if r.InstallBy != nil && until.After(*r.InstallBy) {
			until = *r.InstallBy
		}
		_, err = s.tx.ExecContext(ctx, `DELETE FROM fleet_ws_download WHERE expires_at<=$1 OR digest IN (
 SELECT digest FROM fleet_ws_download WHERE workstation=$2 ORDER BY expires_at DESC OFFSET 3)`, s.now, r.ID)
		if err != nil {
			return unavailable
		}
		_, err = s.tx.ExecContext(ctx, `INSERT INTO fleet_ws_download(digest,workstation,generation,expires_at,image_sha) VALUES($1,$2,$3,$4,$5)`, digest(ticket), r.ID, r.Generation, until, sum)
		if err != nil {
			return unavailable
		}
		result = wsChanged(fresh)
		result.Download = &wsDownload{URL: m.origin + downloadPrefix + ticket + ".iso", Filename: r.Hostname + ".iso", Version: m.release, Size: m.size, SHA256: sum, ExpiresAt: until}
		return nil
	})
	return result, err
}

func (p *provider) serveWorkstation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	m := p.media
	trimmed, ok := strings.CutPrefix(r.URL.Path, downloadPrefix)
	ticket, extension := strings.CutSuffix(trimmed, ".iso")
	if appEnded() || m == nil || p.db == nil || !ok || !extension || len(ticket) != 43 || r.URL.RawQuery != "" || r.URL.RawPath != "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	select {
	case m.serving <- struct{}{}:
		defer func() { <-m.serving }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	var a queue.Actor
	var id, sum string
	var generation int
	err := p.db.QueryRowContext(ctx, `SELECT w.account,w.person,w.id,d.generation,d.image_sha FROM fleet_ws_download d
 JOIN fleet_workstation w ON d.workstation=w.id WHERE d.digest=$1 AND d.expires_at>$2`, digest(ticket), p.now()).Scan(&a.Account, &a.Person, &id, &generation, &sum)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var row *wsRow
	err = p.open(ctx, a, queue.Machines, func(s *session) error {
		var err error
		row, err = s.ownWorkstation(ctx, a, id)
		if err != nil || row == nil || row.Generation != generation || !s.allowMedia(a, row, m) {
			return denied
		}
		return nil
	})
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f, stream, err := m.stream(row)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Disposition", `attachment; filename="`+row.Hostname+`.iso"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", strconv.Quote(sum))
	if r.Method == http.MethodGet {
		w = &workstationWriter{ResponseWriter: w}
	}
	http.ServeContent(w, r, row.Hostname+".iso", time.Time{}, stream)
}

// The ordinary server deadline is short enough to cut off a multi-gigabyte
// installer. Extend it only while sending an authorized image or range. A
// stopped reader must release its slot, and one response has a hard limit.
// Each subsequent request, including a resume, still needs a current ticket.
type workstationWriter struct {
	http.ResponseWriter
	stop, deadline time.Time
}

func (w *workstationWriter) WriteHeader(code int) {
	if code == http.StatusOK || code == http.StatusPartialContent {
		w.stop = time.Now().Add(time.Hour)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *workstationWriter) Write(b []byte) (int, error) {
	if w.stop.IsZero() {
		return w.ResponseWriter.Write(b)
	}
	now := time.Now()
	if !now.Before(w.stop) || (!w.deadline.IsZero() && !now.Before(w.deadline)) {
		return 0, context.DeadlineExceeded
	}
	// Refresh at most once every 15 seconds while a reader makes progress.
	if w.deadline.Before(w.stop) && w.deadline.Sub(now) <= 45*time.Second {
		until := now.Add(time.Minute)
		if until.After(w.stop) {
			until = w.stop
		}
		err := http.NewResponseController(w.ResponseWriter).SetWriteDeadline(until)
		if err != nil && !errors.Is(err, http.ErrNotSupported) && !errors.Is(err, os.ErrNoDeadline) {
			return 0, err
		}
		w.deadline = until
	}
	return w.ResponseWriter.Write(b)
}
