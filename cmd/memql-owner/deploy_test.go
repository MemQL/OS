package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/internal/deploycmd"
)

// fakeOSDeploy writes a stand-in for os-deploy that records its environment
// and arguments, then runs body. It runs with whatever environment the owner
// tool gives it, so it names every program by its full path.
func fakeOSDeploy(t *testing.T, body string) (binary, record string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	binary = filepath.Join(dir, "os-deploy")
	script := "#!/bin/sh\n/usr/bin/env > '" + record + ".env'\nprintf '%s\\n' \"$@\" > '" + record + ".args'\nprintf '%s\\n' \"$MEMQL_ACS_ACCESS_KEY\" >> '" + record + ".keys'\n" + body + "\n"
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary, record
}

// memqlVariables returns the MEMQL_ variables os-deploy received.
func memqlVariables(t *testing.T, record string) []string {
	t.Helper()
	b, err := os.ReadFile(record + ".env")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.HasPrefix(line, "CANARY_FROM_PARENT=") {
			t.Errorf("os-deploy inherited the parent's environment: %s", line)
		}
		if strings.HasPrefix(line, "MEMQL_") {
			got = append(got, line)
		}
	}
	slices.Sort(got)
	return got
}

func noSecret(t *testing.T) func(string) (string, error) {
	return func(string) (string, error) {
		t.Error("asked for a secret this command does not take")
		return "", nil
	}
}

const testEndpoint = "wss://api.example.test"

// The API's web address, which every instance has: people's browsers use it.
func TestTheAPIsAddressFollowsTheIdentityAddress(t *testing.T) {
	for in, want := range map[string]string{
		"https://identity.example.test":      "wss://api.example.test",
		"https://identity.lab.example.test":  "wss://api.lab.example.test",
		"https://login.example.test":         "",
		"https://identity.":                  "",
		"https://identity.example.test:8443": "",
		"http://identity.example.test":       "",
	} {
		got, err := apiAddress(in)
		if want == "" {
			if err == nil {
				t.Errorf("%s: got %q, want an error", in, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestDeployGivesOSDeployOnlyTheEndpointAndToken(t *testing.T) {
	t.Setenv("CANARY_FROM_PARENT", "x")
	t.Setenv("MEMQL_REPO_TOKEN", "from-the-parent")
	binary, record := fakeOSDeploy(t, `printf '{"packages":[]}\n'`)
	var out bytes.Buffer
	d := deployer{binary: binary, endpoint: testEndpoint, readSecret: noSecret(t), stdout: &out, stderr: io.Discard}
	if err := d.run(context.Background(), "owner-token", []string{"list"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"MEMQL_ACCESS_TOKEN=owner-token", "MEMQL_ENDPOINT=" + testEndpoint}
	if got := memqlVariables(t, record); !slices.Equal(got, want) {
		t.Errorf("os-deploy got %q, want %q", got, want)
	}
	if out.String() != "{\"packages\":[]}\n" {
		t.Errorf("printed %q", out.String())
	}
	args, _ := os.ReadFile(record + ".args")
	if string(args) != "list\n" {
		t.Errorf("os-deploy got arguments %q", args)
	}
}

func TestDeployReadsEachCommandsSecretAtThePrompt(t *testing.T) {
	for _, c := range []struct {
		args             []string
		variable, prompt string
	}{
		{[]string{"credential", "--label", "sample-read"}, "MEMQL_REPO_TOKEN", "GitHub"},
		{[]string{"sandbox-store", "--site", "s", "--domain", "shop.myshopify.com"}, "MEMQL_STOREFRONT_TOKEN", "Storefront"},
		{[]string{"store", "--site", "s", "--domain", "shop.myshopify.com"}, "MEMQL_STOREFRONT_TOKEN", "Storefront"},
	} {
		binary, record := fakeOSDeploy(t, `printf '{"ok":true}\n'`)
		var asked []string
		read := func(prompt string) (string, error) {
			asked = append(asked, prompt)
			return "  the-secret\n", nil
		}
		d := deployer{binary: binary, endpoint: testEndpoint, readSecret: read, stdout: io.Discard, stderr: io.Discard}
		if err := d.run(context.Background(), "owner-token", c.args); err != nil {
			t.Fatalf("%s: %v", c.args[0], err)
		}
		if len(asked) != 1 || !strings.Contains(asked[0], c.prompt) {
			t.Errorf("%s: prompts %q, want one naming %s", c.args[0], asked, c.prompt)
		}
		want := []string{"MEMQL_ACCESS_TOKEN=owner-token", "MEMQL_ENDPOINT=" + testEndpoint, c.variable + "=the-secret"}
		slices.Sort(want)
		if got := memqlVariables(t, record); !slices.Equal(got, want) {
			t.Errorf("%s: os-deploy got %q, want %q", c.args[0], got, want)
		}
	}
}

// Without its secret, the real os-deploy stops before it connects and names
// the variable it reads. The tool must ask for exactly those secrets, so a
// command that takes a new one fails here until it has a prompt.
func TestDeployKnowsEverySecretOSDeployTakes(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "os-deploy")
	if out, err := exec.Command("go", "build", "-o", binary, "../os-deploy").CombinedOutput(); err != nil {
		t.Fatalf("cannot build os-deploy: %v\n%s", err, out)
	}
	help, err := exec.Command(binary, "--help").Output()
	if err != nil {
		t.Fatal(err)
	}
	optional, choice := regexp.MustCompile(`\[[^\[\]]*\]`), regexp.MustCompile(`\|\S+`)
	named := regexp.MustCompile(`^set (MEMQL_\w+) for this operation\n$`)
	asked := 0
	for _, line := range strings.Split(string(help), "\n") {
		if !strings.HasPrefix(line, "  ") {
			continue // not a command's line
		}
		for optional.MatchString(line) {
			line = optional.ReplaceAllString(line, "")
		}
		args := strings.Fields(choice.ReplaceAllString(line, ""))
		cmd := exec.Command(binary, args...)
		cmd.Env = []string{"MEMQL_ENDPOINT=127.0.0.1:1", "MEMQL_ACCESS_TOKEN=t"}
		out, _ := cmd.CombinedOutput()
		want := ""
		if m := named.FindSubmatch(out); m != nil {
			want, asked = string(m[1]), asked+1
		} else if strings.Contains(string(out), "invalid command") {
			t.Errorf("os-deploy does not take its own help's line %q", args)
		}
		if got, prompt := secretFor(args[0]); got != want || (prompt == "") != (want == "") {
			t.Errorf("%s: the tool asks for %q with %q, os-deploy reads %q", args[0], got, prompt, want)
		}
	}
	if asked == 0 {
		t.Error("no command of os-deploy asked for a secret: this test no longer reads its help")
	}
}

func TestDeployRefusesAnEmptySecret(t *testing.T) {
	binary, record := fakeOSDeploy(t, `printf '{"ok":true}\n'`)
	empty := func(string) (string, error) { return " \n", nil }
	d := deployer{binary: binary, endpoint: testEndpoint, readSecret: empty, stdout: io.Discard, stderr: io.Discard}
	if err := d.run(context.Background(), "owner-token", []string{"credential", "--label", "x"}); err == nil {
		t.Fatal("ran with an empty secret")
	}
	if _, err := os.Stat(record + ".env"); err == nil {
		t.Error("os-deploy ran")
	}
}

func TestDeployWithholdsOutputThatShowsACredential(t *testing.T) {
	for name, body := range map[string]string{
		"the token on stdout":  `printf '{"token":"%s"}\n' "$MEMQL_ACCESS_TOKEN"`,
		"the secret on stderr": `printf 'bad token %s\n' "$MEMQL_REPO_TOKEN" >&2; exit 1`,
	} {
		binary, _ := fakeOSDeploy(t, body)
		var out, errOut bytes.Buffer
		read := func(string) (string, error) { return "repo-secret", nil }
		d := deployer{binary: binary, endpoint: testEndpoint, readSecret: read, stdout: &out, stderr: &errOut}
		err := d.run(context.Background(), "owner-token", []string{"credential", "--label", "x"})
		if err == nil || !strings.Contains(err.Error(), "withheld") {
			t.Errorf("%s: got %v, want the output withheld", name, err)
		}
		if out.Len() != 0 || errOut.Len() != 0 {
			t.Errorf("%s: printed %q and %q", name, out.String(), errOut.String())
		}
	}
}

func TestDeployReportsOSDeployFailing(t *testing.T) {
	binary, _ := fakeOSDeploy(t, `printf 'the instance could not complete the operation\n' >&2; exit 1`)
	var errOut bytes.Buffer
	d := deployer{binary: binary, endpoint: testEndpoint, readSecret: noSecret(t), stdout: io.Discard, stderr: &errOut}
	if err := d.run(context.Background(), "owner-token", []string{"list"}); err == nil {
		t.Fatal("a failed os-deploy was reported as success")
	}
	if errOut.String() != "the instance could not complete the operation\n" {
		t.Errorf("stderr %q", errOut.String())
	}
}

// A program that never ran showed nothing, so nothing was withheld.
func TestDeploySaysWhenOSDeployDoesNotStart(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "os-deploy")
	if err := os.WriteFile(binary, nil, 0o600); err != nil { // not a program
		t.Fatal(err)
	}
	for _, args := range [][]string{{"list"}, acsArgs} {
		err := acsDeployer(binary, io.Discard, io.Discard).run(context.Background(), "owner-token", args)
		if err == nil || !strings.HasPrefix(err.Error(), "os-deploy did not start: ") {
			t.Errorf("%s: got %v, want it to say that os-deploy did not start", args[0], err)
		}
	}
}

func TestDeploySignsInWithTheSavedPasskey(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := savedPasskey(t, f)
	binary, record := fakeOSDeploy(t, `printf '{"packages":[]}\n'`)
	d := deployer{binary: binary, endpoint: testEndpoint, readSecret: noSecret(t), stdout: io.Discard, stderr: io.Discard}
	if err := ownerDeploy(context.Background(), f.signer(t, keyPath), d, []string{"list"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"MEMQL_ACCESS_TOKEN=" + tok, "MEMQL_ENDPOINT=" + testEndpoint}
	if got := memqlVariables(t, record); !slices.Equal(got, want) {
		t.Errorf("os-deploy got %q, want %q", got, want)
	}
}

// The instance decides what each person may do, so deploy lets anybody with a
// sign-in try, and says as whom before the command runs. Somebody whose sign-in
// is off gets no further, and neither does somebody the service cannot read.
func TestDeployWorksForAnybodyWithASignIn(t *testing.T) {
	for role, person := range map[string]string{"viewer": exampleName + " (" + exampleEmail + ")", "owner": exampleName + " (" + exampleEmail + ")", "": ""} {
		f := newFakeIdentity(t, func(f *fakeIdentity) { f.role = role })
		who := f.signer(t, savedPasskey(t, f))
		var notes bytes.Buffer
		who.notes = &notes
		binary, record := fakeOSDeploy(t, `printf 'from the command\n' >&2`)
		d := deployer{binary: binary, endpoint: testEndpoint, readSecret: noSecret(t), stdout: io.Discard, stderr: &notes}
		err := ownerDeploy(t.Context(), who, d, []string{"my-access"})
		_, ran := os.Stat(record + ".env")
		if person == "" {
			if err == nil || ran == nil {
				t.Errorf("a sign-in with no role ran the command: %v", err)
			}
			continue
		}
		if err != nil || ran != nil {
			t.Fatalf("%s: %v, %v", role, err, ran)
		}
		if want := "The command runs as " + person + ".\nfrom the command\n"; notes.String() != want {
			t.Errorf("%s: said %q, want %q", role, notes.String(), want)
		}
		if opened, standing := f.standing(); opened != 1 || standing != 0 {
			t.Errorf("%s: %d of %d sessions stand", role, standing, opened)
		}
	}
}

func TestDeployAsksForTheSecretBeforeSigningIn(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := savedPasskey(t, f)
	binary, record := fakeOSDeploy(t, `printf '{"ok":true}\n'`)
	asked := 0
	read := func(string) (string, error) {
		asked++
		if f.begun.Load() != 0 {
			t.Error("signed in before the secret was typed")
		}
		return "repo-secret", nil
	}
	d := deployer{binary: binary, endpoint: testEndpoint, readSecret: read, stdout: io.Discard, stderr: io.Discard}
	if err := ownerDeploy(context.Background(), f.signer(t, keyPath), d, []string{"credential", "--label", "x"}); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Errorf("asked %d times, want once", asked)
	}
	if f.tokens.Load() != 1 {
		t.Errorf("signed in %d times, want once", f.tokens.Load())
	}
	want := []string{"MEMQL_ACCESS_TOKEN=" + tok, "MEMQL_ENDPOINT=" + testEndpoint, "MEMQL_REPO_TOKEN=repo-secret"}
	if got := memqlVariables(t, record); !slices.Equal(got, want) {
		t.Errorf("os-deploy got %q, want %q", got, want)
	}
}

func TestDeployNeedsASignIn(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := brokenKey(t)
	binary, record := fakeOSDeploy(t, `printf '{}\n'`)
	d := deployer{binary: binary, endpoint: testEndpoint, readSecret: noSecret(t), stdout: io.Discard, stderr: io.Discard}
	err := ownerDeploy(context.Background(), f.signer(t, keyPath), d, []string{"list"})
	if err == nil || !strings.Contains(err.Error(), keyPath) {
		t.Fatalf("got %v, want an error naming %s", err, keyPath)
	}
	if _, err := os.Stat(record + ".env"); err == nil {
		t.Error("os-deploy ran without a sign-in")
	}
}

func TestDeployRunsTheOSDeployBesideIt(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	err = deployNextToThisTool(context.Background(), signer{id: Identity{Origin: engineOrigin}, keyPath: keyIn(t)}, testEndpoint, []string{"list"}, io.Discard, io.Discard)
	if want := "os-deploy is missing; it belongs at " + filepath.Join(filepath.Dir(self), "os-deploy"); err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// Under go test the standard input is no terminal, as in a pipe or a script.
func TestSecretsAreOnlyReadFromATerminal(t *testing.T) {
	const want = "this command asks for a secret; run it in a terminal"
	if got, err := terminalSecret("Secret"); err == nil || got != "" || err.Error() != want {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
}

func TestChangedKeyChangesOnlyTheFirstCharacter(t *testing.T) {
	for in, want := range map[string]string{
		"AAAA": "BAAA", "Zabc": "aabc", "zabc": "0abc", "9abc": "+abc",
		"+abc": "/abc", "/abc": "Aabc", "-abc": "Aabc",
	} {
		if got := changedKey(in); got != want {
			t.Errorf("changedKey(%q) = %q, want %q", in, got, want)
		}
	}
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	got := changedKey(key)
	if len(key) != 44 || len(got) != 44 || got[0] == key[0] || got[1:] != key[1:] {
		t.Errorf("changedKey(%q) = %q", key, got)
	}
	a, err1 := base64.StdEncoding.DecodeString(key)
	b, err2 := base64.StdEncoding.DecodeString(got)
	if err1 != nil || err2 != nil || len(a) != len(b) {
		t.Errorf("the changed key does not decode to as many bytes: %v %v", err1, err2)
	}
}

// The tool tells a refused key from any other failure by os-deploy's sentence.
func TestARefusalIsOSDeploysOwnSentence(t *testing.T) {
	refusing := func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return []map[string]any{{"reason": "connection_refused"}}, nil
	}
	if _, err := deploycmd.EmailConnection(context.Background(), refusing, acsEndpoint, acsKey); err == nil || err.Error() != acsRefusal {
		t.Errorf("os-deploy says %v, the tool looks for %q", err, acsRefusal)
	}
}

const (
	acsKey      = "k3yK3yK3yK3yK3yK3yK3yK3yK3yK3yK3yK3yK3yK3yK="
	acsJSON     = `{"endpoint":"https://x.communication.azure.com","status":"connected","fingerprint":"f"}`
	acsEndpoint = "https://x.communication.azure.com"
)

// acsFake refuses every key but acsKey.
func acsFake(t *testing.T) (binary, record string) {
	return fakeOSDeploy(t, `if [ "$MEMQL_ACS_ACCESS_KEY" = '`+acsKey+`' ]; then printf '`+acsJSON+`\n'; else printf '`+acsRefusal+`\n' >&2; exit 1; fi`)
}

func acsKeys(t *testing.T, record string) []string {
	t.Helper()
	b, err := os.ReadFile(record + ".keys")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestEmailConnectionTriesAChangedKeyFirst(t *testing.T) {
	binary, record := acsFake(t)
	var asked []string
	read := func(prompt string) (string, error) {
		asked = append(asked, prompt)
		return "  " + acsKey + "\n", nil
	}
	var out, errOut bytes.Buffer
	d := deployer{binary: binary, endpoint: testEndpoint, readSecret: read, stdout: &out, stderr: &errOut}
	args := []string{"email-connection", "--endpoint", acsEndpoint}
	if err := d.run(context.Background(), "owner-token", args); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || !strings.Contains(asked[0], "Azure Communication Services") {
		t.Errorf("prompts %q, want one naming Azure Communication Services", asked)
	}
	if got := acsKeys(t, record); !slices.Equal(got, []string{changedKey(acsKey), acsKey}) {
		t.Errorf("keys sent %q", got)
	}
	if out.String() != acsJSON+"\n" {
		t.Errorf("stdout %q", out.String())
	}
	if !strings.Contains(errOut.String(), "A key with one character changed was not accepted, as it must be.") {
		t.Errorf("stderr %q", errOut.String())
	}
	want := []string{"MEMQL_ACCESS_TOKEN=owner-token", "MEMQL_ACS_ACCESS_KEY=" + acsKey, "MEMQL_ENDPOINT=" + testEndpoint}
	if got := memqlVariables(t, record); !slices.Equal(got, want) {
		t.Errorf("last run got %q, want %q", got, want)
	}
}

func acsDeployer(binary string, out, errOut io.Writer) deployer {
	read := func(string) (string, error) { return acsKey, nil }
	return deployer{binary: binary, endpoint: testEndpoint, readSecret: read, stdout: out, stderr: errOut}
}

var acsArgs = []string{"email-connection", "--endpoint", acsEndpoint}

func TestEmailConnectionStopsWhenAChangedKeyIsAccepted(t *testing.T) {
	binary, record := fakeOSDeploy(t, `printf '`+acsJSON+`\n'`)
	var out, errOut bytes.Buffer
	err := acsDeployer(binary, &out, &errOut).run(context.Background(), "owner-token", acsArgs)
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Errorf("printed %q and %q", out.String(), errOut.String())
	}
	want := "the resource accepted a key with one character changed, so its check proves nothing; the instance now holds that changed key, and the real key was not sent"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
	if got := acsKeys(t, record); len(got) != 1 {
		t.Errorf("keys sent %q, want one", got)
	}
}

func TestEmailConnectionCallsALateRefusalInconclusive(t *testing.T) {
	for _, c := range []struct {
		took  time.Duration
		keys  int
		fails bool
	}{{10 * time.Second, 1, true}, {9900 * time.Millisecond, 2, false}} {
		binary, record := acsFake(t)
		start := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
		times := []time.Time{start, start.Add(c.took)}
		var errOut bytes.Buffer
		d := acsDeployer(binary, io.Discard, &errOut)
		d.now = func() time.Time {
			now := times[0]
			if len(times) > 1 {
				times = times[1:]
			}
			return now
		}
		err := d.run(context.Background(), "owner-token", acsArgs)
		want := "the resource took 10 seconds or more to refuse a key with one character changed, which may mean it did not answer; nothing was stored and the real key was not sent; run it again"
		if c.fails && (err == nil || err.Error() != want) {
			t.Errorf("%v: got %v, want %q", c.took, err, want)
		}
		if !c.fails && err != nil {
			t.Errorf("%v: %v", c.took, err)
		}
		if notice := strings.Contains(errOut.String(), "A key with one character changed was not accepted, as it must be."); notice == c.fails {
			t.Errorf("%v: notice shown %v, stderr %q", c.took, notice, errOut.String())
		}
		if got := acsKeys(t, record); len(got) != c.keys {
			t.Errorf("%v: keys sent %q, want %d", c.took, got, c.keys)
		}
	}
}

func TestEmailConnectionStopsAtAnyOtherFailure(t *testing.T) {
	const sentence = "the endpoint must be https://RESOURCE.communication.azure.com, with no port, path or query"
	binary, record := fakeOSDeploy(t, `printf '`+sentence+`\n' >&2; exit 1`)
	var errOut bytes.Buffer
	if err := acsDeployer(binary, io.Discard, &errOut).run(context.Background(), "owner-token", acsArgs); err == nil {
		t.Fatal("a failed os-deploy was reported as success")
	}
	if errOut.String() != sentence+"\n" {
		t.Errorf("stderr %q", errOut.String())
	}
	if got := acsKeys(t, record); len(got) != 1 {
		t.Errorf("keys sent %q, want one", got)
	}
}

func TestEmailConnectionWithholdsAKeyInTheOutput(t *testing.T) {
	binary, _ := fakeOSDeploy(t, `printf '%s\n' "$MEMQL_ACS_ACCESS_KEY" >&2; exit 1`)
	var out, errOut bytes.Buffer
	err := acsDeployer(binary, &out, &errOut).run(context.Background(), "owner-token", acsArgs)
	if err == nil || !strings.Contains(err.Error(), "withheld") {
		t.Errorf("got %v, want the output withheld", err)
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Errorf("printed %q and %q", out.String(), errOut.String())
	}
}

func TestEmailConnectionWithholdsACredentialFromTheRealRun(t *testing.T) {
	wrong := changedKey(acsKey)
	for name, shown := range map[string]string{
		"the real key":    "$MEMQL_ACS_ACCESS_KEY",
		"the token":       "$MEMQL_ACCESS_TOKEN",
		"the changed key": wrong,
	} {
		binary, _ := fakeOSDeploy(t, `if [ "$MEMQL_ACS_ACCESS_KEY" = '`+acsKey+`' ]; then printf 'seen %s\n' "`+shown+`" >&2; exit 1; else printf '`+acsRefusal+`\n' >&2; exit 1; fi`)
		var out, errOut bytes.Buffer
		err := acsDeployer(binary, &out, &errOut).run(context.Background(), "owner-token", acsArgs)
		if err == nil || !strings.Contains(err.Error(), "withheld") {
			t.Errorf("%s: got %v, want the output withheld", name, err)
		}
		if strings.Contains(out.String()+errOut.String(), shown) || strings.Contains(out.String()+errOut.String(), "seen") {
			t.Errorf("%s: printed %q and %q", name, out.String(), errOut.String())
		}
	}
}

// The delivery-report receiver's secret is the one Event Grid sends with each
// report. The tool asks for it with typing hidden, sends it as
// MEMQL_ACS_FEEDBACK_SECRET, passes the arguments on as they are, and runs
// os-deploy once: unlike email-connection's key, there is nothing to probe
// with a changed copy.
func TestEmailFeedbackAsksForTheReceiverSecret(t *testing.T) {
	const secret = "s3cretS3cretS3cretS3cretS3cretS3cret+/="
	const set = `{"status":"set","fingerprint":"f"}`
	binary, record := fakeOSDeploy(t, `if [ "$MEMQL_ACS_FEEDBACK_SECRET" = '`+secret+`' ]; then printf '%s\n' '`+set+`'; else exit 1; fi`)
	var asked []string
	read := func(prompt string) (string, error) {
		asked = append(asked, prompt)
		return " " + secret + "\n", nil
	}
	var out, errOut bytes.Buffer
	d := deployer{binary: binary, endpoint: testEndpoint, readSecret: read, stdout: &out, stderr: &errOut}
	args := []string{"email-feedback", "--account", "self", "--subscription", "delivery-reports",
		"--topic", "/subscriptions/s/resourceGroups/g/providers/Microsoft.Communication/CommunicationServices/n"}
	if err := d.run(context.Background(), "owner-token", args); err != nil {
		t.Fatalf("%v (stderr %q)", err, errOut.String())
	}
	if len(asked) != 1 || !strings.Contains(asked[0], "Event Grid") {
		t.Errorf("prompts %q, want one naming Event Grid", asked)
	}
	want := []string{"MEMQL_ACCESS_TOKEN=owner-token", "MEMQL_ACS_FEEDBACK_SECRET=" + secret, "MEMQL_ENDPOINT=" + testEndpoint}
	if got := memqlVariables(t, record); !slices.Equal(got, want) {
		t.Errorf("os-deploy got %q, want %q", got, want)
	}
	b, err := os.ReadFile(record + ".args")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(strings.TrimSpace(string(b)), "\n"); !slices.Equal(got, args) {
		t.Errorf("os-deploy arguments %q, want %q", got, args)
	}
	if out.String() != set+"\n" {
		t.Errorf("stdout %q", out.String())
	}
}
