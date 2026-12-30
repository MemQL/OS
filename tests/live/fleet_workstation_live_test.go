//go:build live

package live

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/fleet/machine"
	ws "github.com/MemQL/OS/fleet/machine/workstation"
)

// Each node takes ownership of its own signer descriptor. No signing material
// is persisted in the test image, environment, fixture or node logs.
func workstationSigner(t *testing.T, key ed25519.PrivateKey) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	seed := key.Seed()
	defer clear(seed)
	if _, err = w.Write(seed); err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Dup(int(r.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	syscall.CloseOnExec(fd)
	t.Setenv("MEMQL_WORKSTATION_SIGNER_FD", strconv.Itoa(fd))
}

// Use the actual signed-in task transport, download route and approval
// service. Only the media payload, computer and passkey are stand-ins.
func TestFleetWorkstationPasskeyLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "workstation with passkey"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_FLEET", "on")
	t.Setenv("MEMQL_WORKSTATION_IMAGE", "")
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	t.Setenv("LIVE_SIGNIN_HTTP", signIn)
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	const offset = 65536
	image := bytes.Repeat([]byte{0x55}, 256<<10)
	copy(image[offset:], ws.Blank())
	version := "linux-test"
	base := filepath.Join(t.TempDir(), "linux")
	digest := fmt.Sprintf("%x", sha256.Sum256(image))
	pub := base64.StdEncoding.EncodeToString(public)
	inventory, err := json.Marshal(fm{"version": version, "sha256": digest, "platform": "linux", "arch": "x64", "publicKey": pub, "slotSize": ws.SlotSize, "offset": offset, "size": len(image), "wizard": true, "files": fm{"./memql/memql-wizard": strings.Repeat("1", 64)}})
	if err != nil || os.WriteFile(base+".iso", image, 0600) != nil || os.WriteFile(base+".json", inventory, 0600) != nil {
		t.Fatal("prepare test image")
	}
	t.Setenv("MEMQL_WORKSTATION_IMAGE", base+".iso")
	t.Setenv("MEMQL_WORKSTATION_VERSION", version)
	t.Setenv("MEMQL_WORKSTATION_OFFSET", strconv.Itoa(offset))
	t.Setenv("MEMQL_WORKSTATION_PUBLIC_KEY", pub)
	t.Setenv("MEMQL_WORKSTATION_SHA256", digest)
	t.Setenv("MEMQL_WORKSTATION_BACKUP_PUBLIC_KEY", "")
	workstationSigner(t, key)
	_, apiHTTP, api := startSourceTestNode(t, ctx, "bff")
	t.Setenv("LIVE_API_HTTP", apiHTTP)
	workstationSigner(t, key)
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	task := func(name string, args fm) fm {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); ; {
			result, err := owner.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
			if err == nil && len(result.Rows()) == 1 {
				row := result.Rows()[0]
				if row["ok"] != true {
					t.Fatalf("%s failed with %v", name, row["code"])
				}
				return row
			}
			if name != "fleetWorkstations" || time.Now().After(deadline) {
				t.Fatalf("%s returned no answer (%T)", name, err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	if got := task("fleetWorkstations", nil); len(got["workstations"].([]any)) != 0 {
		t.Fatal("reserved on read")
	}
	reserved := task("fleetWorkstationReserve", fm{"requestId": "00000000-0000-4000-8000-000000000005", "platform": "linux", "arch": "x64", "profileId": "standard", "revision": 1})["workstation"].(fm)
	args := fm{"id": reserved["id"], "generation": 1}
	download := task("fleetWorkstationDownload", args)["download"].(fm)
	location, err := url.Parse(download["url"].(string))
	if err != nil || location.Scheme != "https" || location.Host != "os.test" {
		t.Fatal("wrong origin")
	}
	connectionSecret("download ticket", strings.TrimSuffix(filepath.Base(location.Path), ".iso"))
	file := askNode(t, ctx, sites, http.MethodGet, location.Path, nil)
	if file.status != 200 || len(file.body) != len(image) || fmt.Sprintf("%x", sha256.Sum256(file.body)) != download["sha256"] {
		t.Fatalf("image transfer failed with status %d (%d bytes)", file.status, len(file.body))
	}
	binding, err := ws.Verify(file.body[offset:offset+ws.SlotSize], public, time.Now())
	if err != nil || binding.Hostname != reserved["hostname"] || !binding.Matches(bytes.NewReader(file.body)) {
		t.Fatal("signed image did not match")
	}
	client := aMac(t, sites)
	device := machine.NewWorkstationKey()
	connectionSecret("workstation credential", device)
	target := binding.Target(8)
	if view, e := client.WorkstationCheck(ctx, target); e != nil || view.Hostname != binding.Hostname {
		t.Fatal("check", e)
	}
	ch, e := client.WorkstationRequest(ctx, target, device)
	if e != nil || ch.URL != liveOrigin+"/approve?request="+ch.Request {
		t.Fatal("ask", e)
	}
	connectionSecret("approval request", ch.Request)
	before, e := client.WorkstationClaim(ctx, target, device, ch)
	if e != nil || before.State != machine.Waiting {
		t.Fatal("pairing did not wait for a passkey", e)
	}
	page := fromSignIn(t, ctx, http.MethodGet, "/approve?request="+url.QueryEscape(ch.Request), nil)
	if page.status != 200 || !bytes.Contains(page.body, []byte(binding.Hostname)) || bytes.Contains(page.body, []byte(ch.Number)) {
		t.Fatal("unsafe or missing approval details")
	}
	var begun struct {
		ChallengeID    string
		RequestOptions struct{ PublicKey struct{ Challenge string } }
	}
	fromPage(t, ctx, "/auth/webauthn/login/begin", fm{"purpose": "approve", "request": ch.Request, "number": ch.Number}, &begun)
	var answer struct{ Approved bool }
	fromPage(t, ctx, "/auth/webauthn/login/finish", fm{"challengeId": begun.ChallengeID, "credential": owner.passkey.assert(t, begun.RequestOptions.PublicKey.Challenge, owner.handle)}, &answer)
	if !answer.Approved {
		t.Fatal("passkey refused")
	}
	joined, e := client.WorkstationClaim(ctx, target, device, ch)
	if e != nil || joined.State != machine.Added || joined.ID == "" {
		t.Fatal("pair", e)
	}
	d, e := client.WorkstationContext(ctx, device)
	if e != nil || d.Machine != joined.ID || d.ID != binding.ID || d.Generation != 1 {
		t.Fatal("device link", e)
	}
	if again := askNode(t, ctx, sites, http.MethodGet, location.Path, nil); again.status != 404 {
		t.Fatal("consumed image still available")
	}
	if _, e := client.WorkstationClaim(ctx, target, device, ch); e == nil {
		t.Fatal("approval was reused")
	}
	rows := task("fleetWorkstations", nil)["workstations"].([]any)
	if len(rows) != 1 || rows[0].(fm)["machineId"] != d.Machine || rows[0].(fm)["state"] != "paired" {
		t.Fatal("enrollment not visible")
	}
	for _, input := range []fm{
		{"id": d.ID, "generation": 1, "requestId": "00000000-0000-4000-8000-000000000006"},
		{"id": d.ID, "generation": 1, "requestId": "00000000-0000-4000-8000-000000000008", "resumeEnrollment": true},
	} {
		result, err := owner.queries.ExecuteNamed(ctx, "fleetWorkstationRebuild", call(t, "builtin fleetWorkstationRebuild", input))
		if err != nil || len(result.Rows()) != 1 || result.Rows()[0]["ok"] != false || result.Rows()[0]["code"] != "blocked" {
			t.Fatal("unverified replacement or request to finish enrollment did not return blocked")
		}
	}
	nothingLogged(t, nodeLogPaths(t)...)
}
