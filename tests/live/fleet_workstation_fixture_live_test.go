//go:build live

package live

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
)

const testWorkstationOffset = 65536

// The passkey and individual permission tests both need a release. The only files
// are synthetic media and its public inventory. Give each node its own signer pipe.
func workstationTestImage(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, []byte) {
	t.Helper()
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clear(key) })
	const offset = testWorkstationOffset
	image := bytes.Repeat([]byte{0x55}, 256<<10)
	copy(image[offset:], ws.Blank())
	version := "linux-test"
	base := filepath.Join(t.TempDir(), "linux")
	digest := fmt.Sprintf("%x", sha256.Sum256(image))
	pub := base64.StdEncoding.EncodeToString(public)
	inventory, err := json.Marshal(fm{
		"version": version, "sha256": digest, "platform": "linux", "arch": "x64",
		"publicKey": pub, "slotSize": ws.SlotSize, "offset": offset, "size": len(image),
		"wizard": true, "files": fm{"./memql/memql-wizard": strings.Repeat("1", 64)},
	})
	if err != nil || os.WriteFile(base+".iso", image, 0600) != nil || os.WriteFile(base+".json", inventory, 0600) != nil {
		t.Fatal("prepare test image")
	}
	t.Setenv("MEMQL_WORKSTATION_IMAGE", base+".iso")
	t.Setenv("MEMQL_WORKSTATION_VERSION", version)
	t.Setenv("MEMQL_WORKSTATION_OFFSET", strconv.Itoa(offset))
	t.Setenv("MEMQL_WORKSTATION_PUBLIC_KEY", pub)
	t.Setenv("MEMQL_WORKSTATION_SHA256", digest)
	t.Setenv("MEMQL_WORKSTATION_BACKUP_PUBLIC_KEY", "")
	return public, key, image
}

// A member who may add machines, a Manager and the Owner must be able to
// act on their own reservations. One is new. The other reached Ubuntu and
// expired before pairing, so the rebuild call can finish enrollment only.
type workstationCases struct{ fresh, expired string }

func reserveForTest(request int) fm {
	return fm{"requestId": fmt.Sprintf("00000000-0000-4000-8000-%012d", request), "platform": "linux", "arch": "x64", "profileId": "standard", "revision": 1}
}

func (w *ticking) prepareWorkstations(t *testing.T, people ...*livePerson) {
	t.Helper()
	w.stations = make(map[*livePerson]workstationCases)
	for _, p := range people {
		reserve := func(n int) string {
			t.Helper()
			rows := w.does(t, p, "builtin fleetWorkstationReserve", reserveForTest(n))
			if len(rows) != 1 {
				t.Fatalf("expected one reservation, got %d", len(rows))
			}
			station, _ := rows[0]["workstation"].(fm)
			id, _ := station["id"].(string)
			if id == "" {
				t.Fatal("missing workstation ID")
			}
			return id
		}
		ids := workstationCases{fresh: reserve(1), expired: reserve(2)}
		w.runs(t, `UPDATE fleet_workstation SET created_at=now()-interval '26 hours',
             install_started=now()-interval '25 hours',expires_at=now()-interval '2 hours' WHERE id=$1`, ids.expired)
		w.stations[p] = ids
	}
}

func (w *ticking) workstationArgs(t *testing.T, p *livePerson, name string) fm {
	t.Helper()
	if w.stations == nil || !strings.HasPrefix(name, "fleetWorkstation") {
		return nil
	}
	ids, ok := w.stations[p]
	if !ok {
		// Use an existing target even for a member without the permission.
		// The call must be refused on authority before the target is read.
		ids = w.stations[w.owner]
	}
	switch name {
	case "fleetWorkstationProfile":
		profile := ws.Default()
		profile.Tools = []string{"git"}
		data, err := json.Marshal(profile)
		if err != nil {
			t.Fatal(err)
		}
		return fm{"revision": 1, "profile": string(data)}
	case "fleetWorkstationReserve":
		return reserveForTest(3)
	case "fleetWorkstationDownload", "fleetWorkstationCancel":
		return fm{"id": ids.fresh, "generation": 1}
	case "fleetWorkstationRebuild":
		return fm{"id": ids.expired, "generation": 1, "requestId": "00000000-0000-4000-8000-000000000004", "resumeEnrollment": true}
	}
	return nil
}
