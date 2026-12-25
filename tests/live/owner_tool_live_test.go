//go:build live

package live

// owner_tool_live_test.go -- the owner's program, run as its owner runs it: as
// a process of its own, with a passkey saved on the computer, against an
// instance at its web addresses. What it opens at the sign-in node it ends
// there. A touch in the browser needs the one port that the program waits at,
// so cmd/memql-owner tests that against the sign-in node's own page.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/interface/identity"
)

// webAddresses serves nodes, by host, as an instance is reached: over https,
// through one door in front of them all. It returns the settings that lead a
// program there and let it trust the door's certificate, which nobody else does.
func webAddresses(t *testing.T, nodes map[string]string) []string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	card := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	for host := range nodes {
		card.DNSNames = append(card.DNSNames, host)
	}
	der, err := x509.CreateCertificate(rand.Reader, card, card, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	roots := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	door := httptest.NewUnstartedServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(&url.URL{Scheme: "http", Host: nodes[r.In.Host]})
		r.Out.Host = r.In.Host
		r.Out.Header.Set("X-Forwarded-Proto", "https")
	}})
	door.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	door.StartTLS()
	t.Cleanup(door.Close)
	// The names lead nowhere on this computer. A program that is told of a proxy
	// asks that one for them.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host, ok := strings.CutSuffix(r.Host, ":443"); r.Method != http.MethodConnect || !ok || nodes[host] == "" {
			http.Error(w, "not an address of this instance", http.StatusForbidden)
			return
		}
		there, err := net.Dial("tcp", door.Listener.Addr().String())
		if err != nil {
			http.Error(w, "the door is closed", http.StatusBadGateway)
			return
		}
		defer there.Close()
		w.WriteHeader(http.StatusOK)
		here, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer here.Close()
		go io.Copy(there, here)
		io.Copy(here, there)
	}))
	t.Cleanup(proxy.Close)
	return []string{"HTTPS_PROXY=" + proxy.URL, "SSL_CERT_FILE=" + roots, "GODEBUG=x509sslcertoverrideplatform=1"}
}

func TestOwnerToolLive(t *testing.T) {
	const binary = "bin/memql-owner"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the owner's program through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "the owner's tool"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	const tool = "memql-operator"
	clients, _ := json.Marshal([]fm{
		{"clientId": liveClient, "redirectURIs": []string{liveRedirect}},
		{"clientId": tool, "redirectURIs": []string{liveRedirect}},
	})
	t.Setenv("MEMQL_IDENTITY_REGISTERED_CLIENTS", string(clients))
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	_, web, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	admin := enrol(t, ctx, signIn, owner, "admin")
	admin.connect(t, ctx, api)

	home := t.TempDir()
	saved := filepath.Join(home, "Library", "Application Support", "memql-owner", "identity.test.json")
	if err := os.MkdirAll(filepath.Dir(saved), 0o700); err != nil {
		t.Fatal(err)
	}
	save := func(p *livePerson) {
		t.Helper()
		der, err := x509.MarshalPKCS8PrivateKey(p.passkey.key)
		if err != nil {
			t.Fatal(err)
		}
		file, _ := json.Marshal(fm{"version": 1, "origin": liveOrigin, "credentialId": base64.RawURLEncoding.EncodeToString(p.passkey.credentialID),
			"userHandle": base64.RawURLEncoding.EncodeToString([]byte(p.handle)), "privateKey": base64.StdEncoding.EncodeToString(der), "signCount": p.passkey.signCount})
		if err := os.WriteFile(saved, file, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	settings := append(webAddresses(t, map[string]string{"identity.test": signIn, "api.test": web}), "HOME="+home)
	run := func(command string, options ...string) (out, errOut string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, append([]string{command, "-identity", liveOrigin}, options...)...)
		var o, e bytes.Buffer
		cmd.Env, cmd.Stdout, cmd.Stderr = settings, &o, &e
		err := cmd.Run()
		if exit := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		if (err == nil) != (e.Len() == 0) {
			t.Fatalf("%s: %v, and on stderr %q", command, err, &e)
		}
		return o.String(), e.String()
	}
	// gives runs a command that has to succeed, and returns the part of its
	// output that want has in brackets.
	gives := func(command, want string) string {
		t.Helper()
		out, refusal := run(command)
		part := regexp.MustCompile(want).FindStringSubmatch(out)
		if part == nil {
			t.Fatalf("%s: %d bytes of another output, and on stderr %q", command, len(out), refusal)
		}
		return part[1]
	}
	// open counts the sessions that p has, and those the program opened.
	open := func(p *livePerson) (all, ofTheTool int) {
		t.Helper()
		rows := p.mustRows(t, ctx, "authSessionsForSelf", call(t, "query authSessionsForSelf", nil))
		for _, row := range rows {
			if row["clientId"] == tool {
				ofTheTool++
			}
		}
		return len(rows), ofTheTool
	}
	leavesNothing := func(p *livePerson) {
		t.Helper()
		if _, n := open(p); n != 0 {
			t.Errorf("%d sessions of the program are still open", n)
		}
	}
	refuses := func(want string) {
		t.Helper()
		if out, refusal := run("check"); out != "" || refusal != "memql-owner: "+want+"\n" {
			t.Errorf("got %q and %q, want %q", out, refusal, want)
		}
	}

	save(owner)
	gives("check", `^(Signed in as the owner\.)\n$`)
	connectionSecret("owner's recovery key", gives("recovery-key", `^Owner recovery key .*\n(\S+)\n$`))
	// The program is told of no PATH here, so it finds nothing to open a browser
	// with. With -open the link is not shown then either.
	if out, refusal := run("passkey-link", "-open"); out != "" || refusal != "memql-owner: could not open the browser; run the command again without -open\n" {
		t.Errorf("passkey-link -open: %d bytes of output, and on stderr %q", len(out), refusal)
	}
	code := gives("passkey-link", `(?m)^https://os\.test/identity/enroll#code=(\S+)$`)
	connectionSecret("enrolment code", code)
	// The instance has no sandbox, so there is no ticket for one either.
	out, refusal := run("ticket", "-host", "test--none.test", "-site", strings.Repeat("a", 64), "-challenge", strings.Repeat("b", 64))
	if out != "" || !regexp.MustCompile(`^memql-owner: the API refused; reference ERR-[0-9a-f]{32}\n$`).MatchString(refusal) {
		t.Errorf("ticket: got %q and %q", out, refusal)
	}
	leavesNothing(owner)

	// The link adds a passkey, and with that one the owner signs in elsewhere.
	// signout ends all of the owner's sessions, and its own.
	elsewhere := &livePerson{passkey: newPasskey(t, liveOrigin)}
	if status, body := elsewhere.register(t, signIn, "Enrolment "+code); status != http.StatusOK {
		t.Fatalf("a passkey by the link: %d %s", status, body)
	}
	elsewhere.signIn(t, ctx, signIn, "elsewhere")
	all, _ := open(owner)
	if ended := gives("signout", `^Signed out: (\d+) sessions ended, this one included\.\n$`); ended != strconv.Itoa(all+1) {
		t.Errorf("signout ended %s sessions; the owner had %d", ended, all)
	}
	elsewhere.signIn(t, ctx, signIn, "again")
	elsewhere.connect(t, ctx, api)
	if all, _ := open(elsewhere); all != 1 {
		t.Errorf("the owner has %d sessions after signout and one sign-in", all)
	}

	// Who is no owner, or whose passkey it is not, is told so.
	save(&livePerson{passkey: newPasskey(t, liveOrigin), handle: owner.handle})
	refuses("the instance refused the passkey saved at " + saved + ": /auth/webauthn/login/finish: HTTP 401 (assertion_rejected); with -touch you sign in with a passkey your browser holds")
	leavesNothing(elsewhere)
	save(admin)
	refuses("the account that signed in is not an owner of this instance, so nothing was done")
	leavesNothing(admin)
	// deploy is for anybody with a sign-in, and says whose this one is. os-deploy
	// gets no way to this test's addresses, so its command goes no further.
	if out, said := run("deploy", "my-access"); out != "" || !strings.HasPrefix(said, "The command runs as admin (admin@example.test).\nthe API cannot be reached: ") {
		t.Errorf("deploy as an administrator: %q and %q", out, said)
	}
	leavesNothing(admin)
	suspend(t, ctx, elsewhere, "admin-one", true)
	refuses(identity.Refusal("account_not_active"))
	if out, said := run("deploy", "my-access"); out != "" || said != "memql-owner: "+identity.Refusal("account_not_active")+"\n" {
		t.Errorf("deploy as somebody whose sign-in is off: %q and %q", out, said)
	}
}
