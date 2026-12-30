package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/internal/apistream"
	"github.com/MemQL/OS/internal/deploycmd"
	"google.golang.org/protobuf/proto"
	"nhooyr.io/websocket"
)

func TestParseRequiresExplicitRunAndKeepsSecretsOutOfArguments(t *testing.T) {
	for _, args := range [][]string{
		{"confirm", "--package", "sample"},
		{"confirm", "--package", "sample", "--run", "r", "--hostname", "sample.example.test"},
		{"publish", "--package", "sample", "--deployable", "web"},
		{"credential", "--label", "repo", "--token", "sentinel"},
		{"store", "--site", "demo", "--domain", "shop.myshopify.com", "sentinel"},
		{"register", "--package", "sample", "--repo", "https://github.com/test/sample", "--account", "a", "--account", "b"},
		{"status", "--package", "sample", "--deployable", "web"},
	} {
		if _, err := parseCommand(args); err == nil || strings.Contains(err.Error(), "sentinel") {
			t.Errorf("expected safe usage error")
		}
	}
	if _, err := parseCommand([]string{"publish", "--package", "sample", "--run", "r", "--deployable", "web"}); err != nil {
		t.Fatal(err)
	}
}

// TestEmailConnectionReadsTheKeyFromTheEnvironment: the access key is never an
// argument. A command line that names one, or names no endpoint, is refused
// without repeating it, and with no MEMQL_ACS_ACCESS_KEY the command stops
// before it dials.
func TestEmailConnectionReadsTheKeyFromTheEnvironment(t *testing.T) {
	for _, args := range [][]string{
		{"email-connection", "--endpoint", "https://x.communication.azure.com", "--access-key", "sentinel"},
		{"email-connection"},
	} {
		if _, err := parseCommand(args); err == nil || strings.Contains(err.Error(), "sentinel") {
			t.Errorf("%d arguments: %v, want a usage error that does not repeat them", len(args), err)
		}
	}
	t.Setenv("MEMQL_ENDPOINT", "127.0.0.1:1")
	t.Setenv("MEMQL_ACCESS_TOKEN", "fixture-operator-token")
	t.Setenv("MEMQL_CA_FILE", "")
	t.Setenv("MEMQL_ACS_ACCESS_KEY", "")
	if err := os.Unsetenv("MEMQL_ACS_ACCESS_KEY"); err != nil {
		t.Fatal(err)
	}
	err := run(t.Context(), []string{"email-connection", "--endpoint", "https://x.communication.azure.com"}, io.Discard)
	if err == nil || err.Error() != "set MEMQL_ACS_ACCESS_KEY for this operation" {
		t.Errorf("with no key in the environment the command answered %v, want set MEMQL_ACS_ACCESS_KEY for this operation", err)
	}
}

func TestDialCredentialsRequireTLSOutsideLoopback(t *testing.T) {
	for _, endpoint := range []string{"https://api.example.test", "grpcs://api.example.test:443", "127.0.0.1:5050", "[::1]:50051", "grpc://localhost:50051",
		"wss://api.example.test", "wss://api.example.test:8443/", "ws://127.0.0.1:8080", "ws://[::1]:8080", "ws://localhost:8080"} {
		if err := checkEndpoint(endpoint); err != nil {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{"api.example.test:5050", "http://api.example.test", "https://token@host.test", "https://host.test/secret", "https://host.test?token=secret", "unix:///socket", "",
		"ws://api.example.test", "ws://192.0.2.7:8080", "wss://token@host.test", "wss://host.test/memql/ws", "wss://host.test?token=secret", "wss://"} {
		if err := checkEndpoint(endpoint); err == nil {
			t.Errorf("accepted %q", endpoint)
		}
	}
}

func TestRemoteFailuresOnlyPrintVerifiedReference(t *testing.T) {
	const ref = "ERR-0123456789abcdef0123456789abcdef"
	for _, e := range []error{errors.New("private request"), &client.QueryError{Reference: "private request", Code: "private request", Message: "private request"}, &client.QueryError{Reference: ref, Message: "private request", Code: "PermissionDenied"},
		fmt.Errorf("stream closed: %w", &apistream.Closed{Code: 1008, Reason: "private request"}), fmt.Errorf("stream closed: %w", &apistream.Closed{Code: 1008, Reason: ref})} {
		public := publicCallError(e).Error()
		if strings.Contains(public, "private request") {
			t.Fatalf("private output")
		}
		var q *client.QueryError
		var closed *apistream.Closed
		named := errors.As(e, &q) && q.Reference == ref || errors.As(e, &closed) && closed.Reason == ref
		if strings.Contains(public, ref) != named {
			t.Fatalf("incorrect reference handling: %s", public)
		}
	}
}

// What belongs to an app that the instance does not have is told in a sentence, and never in the
// instance's own words.
func TestAnAppThatIsNotThereIsSaid(t *testing.T) {
	err := publicCallError(&client.QueryError{Code: "InvalidArgument", ProtocolCode: "not_licensed", Message: "private request"})
	if says := err.Error(); !strings.Contains(says, "does not have the app") || strings.Contains(says, "private") || strings.Contains(says, "deleted") {
		t.Error(says)
	}
}

// A failure without a reason is what a call gets that the instance does not know.
func TestAFailureWithoutAReasonIsTold(t *testing.T) {
	for _, c := range []struct {
		code, protocol string
		none           bool
	}{{"Internal", "", true}, {"Internal", "UNKNOWN_CONCEPT", false}, {"PermissionDenied", "capability_not_held", false}, {"InvalidArgument", "", false}} {
		var none deploycmd.NoReason
		if err := publicCallError(&client.QueryError{Code: c.code, ProtocolCode: c.protocol}); errors.As(err, &none) != c.none {
			t.Errorf("%s %s: %v", c.code, c.protocol, err)
		}
	}
}

// webAPI serves the API's web address over TLS with a certificate this
// computer does not know, and returns the address with the file that names the
// certificate. It greets a client that carries the token, and answers every
// query with no rows.
func webAPI(t *testing.T, refuse http.HandlerFunc) (address, certificate string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refuse != nil {
			refuse(w, r)
			return
		}
		if r.URL.Path != "/memql/ws" || r.Header.Get("Authorization") != "Bearer fixture-operator-token" {
			t.Errorf("the API was asked for %s as %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		conn.Write(r.Context(), websocket.MessageText, []byte(`{"serverHello":{"nodeId":"node-1","version":"v1"}}`))
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var asked memqlv1.MemqlClientMessage
			if err := proto.Unmarshal(data, &asked); err != nil || asked.GetExecuteQuery() == nil {
				t.Errorf("the API was sent %v: %v", &asked, err)
				return
			}
			conn.Write(context.Background(), websocket.MessageText, fmt.Appendf(nil, `{"correlateTo":%q,"queryResult":{"requestId":%q,"done":true}}`,
				asked.GetMessageId(), asked.GetExecuteQuery().GetRequestId()))
		}
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	certificate = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(certificate, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return "wss" + strings.TrimPrefix(srv.URL, "https"), certificate
}

func TestACommandRunsAtTheAPIsWebAddress(t *testing.T) {
	command := func(refuse http.HandlerFunc) (string, error) {
		t.Helper()
		address, certificate := webAPI(t, refuse)
		t.Setenv("MEMQL_ENDPOINT", address)
		t.Setenv("MEMQL_ACCESS_TOKEN", "fixture-operator-token")
		t.Setenv("MEMQL_CA_FILE", certificate)
		var out bytes.Buffer
		err := run(t.Context(), []string{"list"}, &out)
		return out.String(), err
	}
	if out, err := command(nil); err != nil || out != `{"packages":[]}`+"\n" {
		t.Errorf("the command printed %q: %v", out, err)
	}
	// The API's certificate is checked against this computer's own list where
	// MEMQL_CA_FILE names no other.
	t.Setenv("MEMQL_CA_FILE", "")
	if err := run(t.Context(), []string{"list"}, io.Discard); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("a certificate nobody vouches for: %v", err)
	}
	for _, tc := range []struct {
		status  int
		code    string
		says    string
		saysNot string
	}{
		{http.StatusUnauthorized, "session_revoked", "refused", "try again"},
		{http.StatusServiceUnavailable, "session_check_unavailable", "try again", "refused"},
	} {
		_, err := command(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprintf(w, `{"code":%q}`, tc.code)
		})
		if err == nil {
			t.Errorf("%s: the command ran", tc.code)
			continue
		}
		for _, part := range []string{strconv.Itoa(tc.status), tc.code, tc.says} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%s: %q does not say %q", tc.code, err, part)
			}
		}
		if strings.Contains(err.Error(), tc.saysNot) || strings.Contains(err.Error(), "fixture-operator-token") {
			t.Errorf("%s: the command says %q", tc.code, err)
		}
	}
	if !strings.Contains(usage, "wss://") {
		t.Error("the usage does not name the API's web address")
	}
}

func TestDomainAndSettingsCommandsParse(t *testing.T) {
	for _, args := range [][]string{
		{"domain-add", "--site", "s1"},
		{"domain-add", "--hostname", "www.example.com"},
		{"domain"},
		{"domain-remove"},
		{"credential-revoke"},
		{"credential-revoke", "--label", "old"},
		{"domains"},
		{"settings", "--site", "s1"},
		{"sandbox-settings", "--file", "settings.json"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, args := range [][]string{
		{"domain-add", "--site", "s1", "--hostname", "www.example.com"},
		{"domains", "--site", "s1"},
		{"domain", "--id", "d1"},
		{"domain-remove", "--id", "d1"},
		{"credential-revoke", "--id", "c1"},
		{"settings", "--site", "s1", "--file", "settings.json"},
		{"sandbox-settings", "--site", "s1", "--file", "settings.json"},
	} {
		if _, err := parseCommand(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestSettingsFileIsOneObjectOfStrings(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	got, err := readSettings(write("ok.json", `{"greeting": "hello", "empty": ""}`))
	if err != nil || len(got) != 2 || got["greeting"] != "hello" {
		t.Fatalf("got %v, %v", got, err)
	}
	for name, body := range map[string]string{"list.json": `["a"]`, "number.json": `{"a": 1}`, "nested.json": `{"a": {"b": "c"}}`, "bad.json": `{`, "two.json": `{"a": "b"} {"c": "d"}`} {
		if _, err := readSettings(write(name, body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := readSettings(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("a missing file was accepted")
	}
}

func TestShopperFormsCommandParses(t *testing.T) {
	for _, args := range [][]string{
		{"shopper-forms", "--site", "s", "--state", "maybe"},
		{"shopper-forms", "--site", "s"},
		{"shopper-forms", "--state", "on"},
		{"shopper-forms", "--site", "s", "--state", "ON"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, state := range []string{"on", "off"} {
		c, err := parseCommand([]string{"shopper-forms", "--site", "s", "--state", state})
		if err != nil || c.values["state"] != state {
			t.Errorf("%s: %v %v", state, c, err)
		}
	}
}

func TestWholesaleSettingsCommandParses(t *testing.T) {
	for _, args := range [][]string{
		{"wholesale-settings", "--site", "s", "--store", "st", "--applications", "maybe"},
		{"wholesale-settings", "--site", "s", "--store", "st", "--applications", "OPEN"},
		{"wholesale-settings", "--site", "s", "--applications", "open"},
		{"wholesale-settings", "--store", "st", "--applications", "open"},
		{"wholesale-settings", "--site", "s", "--store", "st"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, state := range []string{"open", "closed"} {
		c, err := parseCommand([]string{"wholesale-settings", "--site", "s", "--store", "st", "--applications", state})
		if err != nil || c.values["applications"] != state {
			t.Fatalf("%s: %v %v", state, c, err)
		}
		var sent map[string]any
		_, err = c.perform(t.Context(), func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			switch op {
			case "builtin wholesaleSetSettings":
				sent = args
				return []map[string]any{{"settingsId": "st"}}, nil
			case "query wholesaleSettingsById":
				return []map[string]any{{"id": "st", "storeId": "st", "siteId": "s", "accountId": "self", "applicationsOpen": state == "open"}}, nil
			}
			return nil, errors.New("unexpected " + op)
		}, "")
		if err != nil || sent["applicationsOpen"] != (state == "open") || sent["storeId"] != "st" || sent["siteId"] != "v1:deployables:site:s" {
			t.Fatalf("%s: sent %v, %v", state, sent, err)
		}
	}
}

// TestWholesaleCommandsParse: the listing takes a limit from 1 to 50, 50 when
// none is given; one application takes a field to reveal, never a bare
// --reveal; and the settings take a fields file, sent only when named.
func TestWholesaleCommandsParse(t *testing.T) {
	for _, args := range [][]string{
		{"wholesale-applications", "--site", "s", "--store", "st", "--limit", "0"},
		{"wholesale-applications", "--site", "s", "--store", "st", "--limit", "51"},
		{"wholesale-applications", "--site", "s", "--store", "st", "--limit", "-1"},
		{"wholesale-applications", "--site", "s", "--store", "st", "--limit", "ten"},
		{"wholesale-applications", "--site", "s", "--store", "st", "--limit", "5x"},
		{"wholesale-applications", "--site", "s", "--limit", "5"},
		{"wholesale-applications", "--store", "st"},
		{"wholesale-application"},
		{"wholesale-application", "--id", "a", "--reveal"},
		{"wholesale-application", "--id", "a", "--reveal", ""},
		{"wholesale-application", "--id", "a", "--reveal", "--limit", "2"},
		{"wholesale-application", "--reveal", "taxId"},
		{"wholesale-settings", "--site", "s", "--store", "st", "--applications", "open", "--fields"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, args := range [][]string{
		{"wholesale-applications", "--site", "s", "--store", "st", "--limit", "1"},
		{"wholesale-applications", "--site", "s", "--store", "st", "--limit", "50"},
		{"wholesale-application", "--id", "a", "--reveal", "taxId"},
		{"wholesale-settings", "--site", "s", "--store", "st", "--applications", "open", "--fields", "fields.json"},
	} {
		if _, err := parseCommand(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}

	for _, line := range []string{
		"wholesale-settings --site ID --store ID --applications open|closed [--fields FILE] [--team-email ADDRESS --team-sender ID | --team-email none]",
		"wholesale-applications --site ID --store ID [--limit N]",
		"wholesale-application --id ID [--reveal FIELD]",
	} {
		if !strings.Contains(usage, "\n  "+line+"\n") {
			t.Errorf("the usage has no line %q", line)
		}
	}

	page := make([]map[string]any, 51)
	for i := range page {
		page[i] = map[string]any{"id": fmt.Sprintf("v1:wholesale:application:a%d", i+1), "storeId": "st"}
	}
	for limit, want := range map[string]int{"": 50, "2": 2} {
		line := []string{"wholesale-applications", "--site", "s", "--store", "st"}
		if limit != "" {
			line = append(line, "--limit", limit)
		}
		c, err := parseCommand(line)
		if err != nil {
			t.Fatal(err)
		}
		out, err := c.perform(t.Context(), func(_ context.Context, op string, _ map[string]any) ([]map[string]any, error) {
			switch op {
			case "query siteById":
				return []map[string]any{{"id": "v1:deployables:site:s", "binding": map[string]any{"storeId": "st"}}}, nil
			case "query applicationsForStore":
				return page, nil
			case "query applicationNoticesForStore":
				return nil, nil
			}
			return nil, errors.New("unexpected " + op)
		}, "")
		listed, _ := out["applications"].([]map[string]any)
		if err != nil || len(listed) != want || out["more"] != true {
			t.Errorf("limit %q: listed %d, more %v, %v; want %d and more", limit, len(listed), out["more"], err, want)
		}
	}

	path := filepath.Join(t.TempDir(), "fields.json")
	if err := os.WriteFile(path, []byte(`[{"name": "segment", "required": true, "enum": ["A", "B"]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, named := range []bool{true, false} {
		line := []string{"wholesale-settings", "--site", "s", "--store", "st", "--applications", "open"}
		if named {
			line = append(line, "--fields", path)
		}
		c, err := parseCommand(line)
		if err != nil {
			t.Fatal(err)
		}
		var sent map[string]any
		_, err = c.perform(t.Context(), func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			switch op {
			case "builtin wholesaleSetSettings":
				sent = args
				return []map[string]any{{"settingsId": "st"}}, nil
			case "query wholesaleSettingsById":
				return []map[string]any{{"id": "st", "storeId": "st", "siteId": "s", "accountId": "self", "applicationsOpen": true}}, nil
			}
			return nil, errors.New("unexpected " + op)
		}, "")
		want := []map[string]any{{"name": "segment", "required": true, "enum": []string{"A", "B"}}}
		if _, has := sent["fields"]; err != nil || has != named || named && !reflect.DeepEqual(sent["fields"], want) {
			t.Errorf("fields named %v: sent %v, %v", named, sent, err)
		}
	}
}

// TestWholesaleMerchantCommandsParse: a merchant's step takes one of its own
// words, and what goes with it.
func TestWholesaleMerchantCommandsParse(t *testing.T) {
	for _, line := range []string{
		"wholesale-decide --id a --decision grantVerified",
		"wholesale-decide --id a",
		"wholesale-decide --decision approve",
		"wholesale-record --id a --what terms-checked",
		"wholesale-record --id a --what access-verified --reference case-1",
		"wholesale-record --id a --what approved",
		"wholesale-document --site s --kind contract --version v1 --file terms.md",
		"wholesale-document --site s --kind terms --file terms.md",
		"wholesale-program --site s --terms required",
		"wholesale-program --site s --follow-up yes",
		"wholesale-export --site s",
		"wholesale-emails",
		"wholesale-emails --site s --contacted-template t",
		"wholesale-send --site s",
	} {
		if _, err := parseCommand(strings.Fields(line)); err == nil {
			t.Errorf("%s: accepted", line)
		}
	}
	for _, line := range []string{
		"wholesale-decide --id a --decision approve",
		"wholesale-decide --id a --decision reject",
		"wholesale-decide --id a --decision revoke",
		"wholesale-record --id a --what terms-checked --reference case-1",
		"wholesale-record --id a --what access-verified",
		"wholesale-document --site s --kind price-sheet --version v1 --file prices.md",
		"wholesale-program --site s",
		"wholesale-program --site s --terms signed --follow-up off",
		"wholesale-work --site s",
		"wholesale-export --site s --file record.json",
		"wholesale-emails --site s",
		"wholesale-emails --site s --store st",
		"wholesale-emails --site s --sender d --terms-template t --approved-template t --rejected-template t --revoked-template none --statement Agreed.",
		"wholesale-send --id a",
	} {
		if _, err := parseCommand(strings.Fields(line)); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
}

// TestAnExportIsANewFileOfItsOwner: the record goes to a file its owner alone can
// read, and never over one that is there.
func TestAnExportIsANewFileOfItsOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.json")
	c, err := parseCommand([]string{"wholesale-export", "--site", "s", "--file", path})
	if err != nil {
		t.Fatal(err)
	}
	call := func(_ context.Context, op string, _ map[string]any) ([]map[string]any, error) {
		if op == "query siteById" {
			return []map[string]any{{"id": "v1:deployables:site:s", "accountId": "self"}}, nil
		}
		return []map[string]any{{"id": "s"}}, nil
	}
	out, err := c.perform(t.Context(), call, "")
	if err != nil || out["applications"] != 0 || out["file"] != path {
		t.Fatalf("printed %v, %v", out, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the file is %v, %v", info, err)
	}
	before, _ := os.ReadFile(path)
	if _, err := c.perform(t.Context(), call, ""); err == nil {
		t.Fatal("a file that was there was written over")
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) || !json.Valid(after) {
		t.Fatalf("the file holds %q", after)
	}
}

// TestWholesaleSettingsNamesTheTeam: the team's address and the sender its
// notices go out as are named together, and "none" alone clears both. Without
// them nothing is sent, so the store keeps what it holds.
func TestWholesaleSettingsNamesTheTeam(t *testing.T) {
	settings := []string{"wholesale-settings", "--site", "s", "--store", "st", "--applications", "open"}
	for _, args := range [][]string{
		{"--team-email", "team@example.test"},
		{"--team-sender", "sender-1"},
		{"--team-email", "none", "--team-sender", "sender-1"},
		{"--team-email", ""},
		{"--team-email"},
	} {
		if _, err := parseCommand(append(slices.Clone(settings), args...)); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, tc := range []struct {
		args          []string
		email, sender any
	}{
		{nil, nil, nil},
		{[]string{"--team-email", "team@example.test", "--team-sender", "sender-1"}, "team@example.test", "sender-1"},
		{[]string{"--team-email", "none"}, "", ""},
	} {
		c, err := parseCommand(append(slices.Clone(settings), tc.args...))
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		var sent map[string]any
		_, err = c.perform(t.Context(), func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			if op == "builtin wholesaleSetTeam" {
				sent = args
			}
			return []map[string]any{{"id": "st", "storeId": "st", "siteId": "s", "accountId": "self", "applicationsOpen": true}}, nil
		}, "")
		if err != nil || sent["email"] != tc.email || sent["senderId"] != tc.sender {
			t.Errorf("%v: sent %v, %v", tc.args, sent, err)
		}
	}
}

// TestReadFieldsTakesOneArrayOfDeclarations: a fields file holds one JSON
// array of declarations, read into their stored form; anything else is
// refused with the reason.
func TestReadFieldsTakesOneArrayOfDeclarations(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	got, err := readFields(write("ok.json", `[{"name": "segment", "required": true, "enum": ["A", "B"]},
		{"name": "branches", "numeric": true, "minimum": 1, "maximum": 9999}, {"name": "taxId", "maxLength": 20, "sealed": true}]`))
	want := []map[string]any{
		{"name": "segment", "required": true, "enum": []string{"A", "B"}},
		{"name": "branches", "numeric": true, "minimum": 1, "maximum": 9999},
		{"name": "taxId", "maxLength": 20, "sealed": true},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("read %v, %v, want %v", got, err, want)
	}
	if got, err := readFields(write("empty.json", `[]`)); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("an empty list read as %#v, %v, want an empty list", got, err)
	}
	for name, c := range map[string]struct{ body, says string }{
		"object.json":  {`{"name": "segment"}`, "one JSON array of field declarations"},
		"broken.json":  {`[{"name": "segment"`, "one JSON array of field declarations"},
		"two.json":     {`[] []`, "one JSON array of field declarations"},
		"unknown.json": {`[{"name": "notes", "sealedd": true}]`, "sealedd"},
		"rule.json":    {`[{"name": "storeId"}]`, `"storeId"`},
		"bounds.json":  {`[{"name": "branches", "numeric": true, "minimum": 5, "maximum": 1}]`, `"branches"`},
	} {
		if got, err := readFields(write(name, c.body)); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: read %v, %v, want a refusal saying %q", name, got, err, c.says)
		}
	}
	if _, err := readFields(filepath.Join(dir, "missing.json")); err == nil || err.Error() != "cannot read the fields file" {
		t.Errorf("a missing file: %v", err)
	}
}

// TestEveryCommandIsInTheUsage: --help lists every command os-deploy runs,
// each as the first word of an indented line.
func TestEveryCommandIsInTheUsage(t *testing.T) {
	listed := map[string]bool{}
	for _, line := range strings.Split(usage, "\n") {
		if words := strings.Fields(line); strings.HasPrefix(line, "  ") && len(words) > 0 {
			listed[words[0]] = true
		}
	}
	for name := range commands {
		if !listed[name] {
			t.Errorf("os-deploy %s is not in the usage", name)
		}
	}
}

// TestEveryCommandNamedToPeopleExists: wherever a person is told to run an
// os-deploy command, in the interface's texts or in a message this
// repository's Go code writes, the command exists and takes every option named
// with it. The interface names each command with its prefix, so that a
// command named alone cannot escape the check.
func TestEveryCommandNamedToPeopleExists(t *testing.T) {
	root := filepath.Join("..", "..")
	named := regexp.MustCompile(`os-deploy ([a-z][a-z-]*)((?: \[?--[a-z][a-z-]*\]?(?: [A-Z][A-Z_]*)?)*)`)
	option := regexp.MustCompile(`--([a-z][a-z-]*)`)
	seen := 0
	// The words after the program's name where a sentence speaks of the program
	// and names no command, as in "os-deploy did not start".
	sentence := []string{"command", "did", "is"}
	check := func(where, text string) {
		for _, m := range named.FindAllStringSubmatch(text, -1) {
			if m[2] == "" && slices.Contains(sentence, m[1]) {
				continue
			}
			seen++
			spec, ok := commands[m[1]]
			if !ok {
				t.Errorf("%s names os-deploy %s, which does not exist", where, m[1])
				continue
			}
			takes := strings.Fields(spec.required + " " + spec.optional + " " + switches[m[1]])
			for _, o := range option.FindAllStringSubmatch(m[2], -1) {
				if !slices.Contains(takes, o[1]) {
					t.Errorf("%s names os-deploy %s --%s, which it does not take", where, m[1], o[1])
				}
			}
		}
	}
	for _, file := range []string{"interface/web/app/src/builtin/views.json", "interface/web/app/src/builtin/app.json"} {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}
		check(file, string(src))
		for name := range commands {
			if !strings.Contains(name, "-") {
				continue
			}
			alone := regexp.MustCompile(`(?:^|[^\w-])` + regexp.QuoteMeta(name) + `(?:$|[^\w-])`)
			prefixed := regexp.MustCompile(`os-deploy ` + regexp.QuoteMeta(name) + `(?:$|[^\w-])`)
			if len(alone.FindAllString(string(src), -1)) > len(prefixed.FindAllString(string(src), -1)) {
				t.Errorf("%s names %s without os-deploy before it", file, name)
			}
		}
	}
	if seen == 0 {
		t.Fatal("the interface names no command")
	}
	// A message is a string literal. Comments are left out.
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" || name == "bin") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if text, err := strconv.Unquote(lit.Value); err == nil {
					check(path, text)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestSwitchesTakeNoValue: a command's switch is named alone, once, and
// never given a value; no other command takes it. email-journey takes the
// state on, paused or archived, and the other email commands their own
// options.
func TestSwitchesTakeNoValue(t *testing.T) {
	c, err := parseCommand([]string{"email-journey", "--id", "j", "--state", "on", "--short-waits"})
	if err != nil || c.values["id"] != "j" || c.values["state"] != "on" || c.values["short-waits"] == "" {
		t.Fatalf("email-journey with --short-waits: %v %v", c, err)
	}
	for _, state := range []string{"on", "paused", "archived"} {
		c, err := parseCommand([]string{"email-journey", "--state", state, "--id", "j"})
		if err != nil || c.values["state"] != state || c.values["short-waits"] != "" {
			t.Errorf("email-journey --state %s: %v %v", state, c, err)
		}
	}
	for _, args := range [][]string{
		{"email-journey", "--id", "j", "--state", "on", "--short-waits=x"},
		{"email-journey", "--id", "j", "--state", "on", "--short-waits="},
		{"email-journey", "--id", "j", "--state", "on", "--short-waits", "--short-waits"},
		{"email-journey", "--id", "j", "--state", "live"},
		{"email-journey", "--id", "j", "--state", "ON"},
		{"email-journey", "--id", "j"},
		{"email-journey", "--id", "j", "--state", "paused", "--goes-to", "3"},
		{"email-journey", "--state", "on"},
		{"email-status", "--account", "self", "--short-waits"},
		{"email-apply", "--account", "self", "--dir", "email", "--short-waits"},
		{"email-apply", "--account", "self"},
		{"email-apply", "--dir", "email"},
		{"email-retry", "--enrollment", "e1"},
		{"email-status"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, args := range [][]string{
		{"email-journey", "--id", "j", "--state", "on", "--goes-to", "3"},
		{"email-apply", "--account", "self", "--dir", "email"},
		{"email-retry", "--journey", "j"},
		{"email-retry", "--journey", "j", "--enrollment", "e1"},
		{"email-status", "--account", "self"},
	} {
		if _, err := parseCommand(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, line := range []string{
		"email-apply --account ID --dir DIR",
		"email-journey --id ID --state on|paused|archived [--short-waits] [--goes-to N]",
		"email-retry --journey ID [--enrollment ID]",
		"email-status --account ID",
	} {
		if !strings.Contains(usage, "\n  "+line+"\n") {
			t.Errorf("the usage has no line %q", line)
		}
	}
	if !strings.Contains(usage, "never turns a journey on") {
		t.Error("the usage does not say that email-apply never turns a journey on")
	}
	if !strings.Contains(strings.Join(strings.Fields(usage), " "), "A run whose email may have gone is not started again") {
		t.Error("the usage does not say that email-retry leaves a run whose email may have gone")
	}
}

// TestEmailApplyNamesAFolderItCannotRead: email-apply names a --dir that is
// missing or is not a folder, and calls nothing.
func TestEmailApplyNamesAFolderItCannotRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "senders.json")
	if err := os.WriteFile(file, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(t.TempDir(), "nope"), file} {
		c, err := parseCommand([]string{"email-apply", "--account", "self", "--dir", dir})
		if err != nil {
			t.Fatal(err)
		}
		called := 0
		_, err = c.perform(t.Context(), func(context.Context, string, map[string]any) ([]map[string]any, error) {
			called++
			return nil, errors.New("unexpected call")
		}, "")
		if err == nil || !strings.Contains(err.Error(), dir) || called != 0 {
			t.Errorf("--dir %s: %v, after %d calls", dir, err, called)
		}
	}
}

// TestTheLinkKeyIsNeverTyped: email-link-key takes its switch, --rotate,
// alone. A key is never typed, as an option, a value or an argument, and the
// command reads none from the environment; the instance is sent the switch as
// it was parsed.
func TestTheLinkKeyIsNeverTyped(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		rotate bool
	}{
		{[]string{"email-link-key"}, false},
		{[]string{"email-link-key", "--rotate"}, true},
	} {
		c, err := parseCommand(tc.args)
		if err != nil || (c.values["rotate"] != "") != tc.rotate {
			t.Fatalf("%v: %v %v", tc.args, c, err)
		}
		var sent []map[string]any
		_, err = c.perform(t.Context(), func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			if op != "builtin campaignLinkKey" {
				t.Errorf("%v called %s", tc.args, op)
			}
			sent = append(sent, args)
			return []map[string]any{{"reason": "ok", "status": "made", "fingerprint": "...lnk1"}}, nil
		}, "")
		if err != nil || !reflect.DeepEqual(sent, []map[string]any{{"rotate": tc.rotate}}) {
			t.Errorf("%v sent %v (%v), want rotate %v alone", tc.args, sent, err, tc.rotate)
		}
	}
	for _, args := range [][]string{
		{"email-link-key", "--rotate=x"},
		{"email-link-key", "--rotate", "--rotate"},
		{"email-link-key", "--key", "sentinel"},
		{"email-link-key", "--key=sentinel"},
		{"email-link-key", "sentinel"},
		{"email-link-key", "--rotate", "sentinel"},
	} {
		if _, err := parseCommand(args); err == nil || strings.Contains(err.Error(), "sentinel") {
			t.Errorf("%v: %v, want a usage error that does not repeat it", args, err)
		}
	}
	if variable, ok := secretVariables["email-link-key"]; ok {
		t.Errorf("email-link-key reads %s from the environment", variable)
	}
	if !strings.Contains(usage, "\n  email-link-key [--rotate]\n") {
		t.Error("the usage has no line for email-link-key")
	}
}

// TestEmailLinksTakesTheAccountTheSiteAndTheHost: email-links needs the
// account, the site and the host, each once and with a value, and takes no
// switch; it sends the three to the instance as they were typed.
func TestEmailLinksTakesTheAccountTheSiteAndTheHost(t *testing.T) {
	c, err := parseCommand([]string{"email-links", "--account", "self", "--site", "s", "--hostname", "h"})
	if err != nil || c.values["account"] != "self" || c.values["site"] != "s" || c.values["hostname"] != "h" {
		t.Fatalf("email-links with its three options: %v %v", c, err)
	}
	var sent []map[string]any
	_, err = c.perform(t.Context(), func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
		if op != "builtin campaignSetLinkHost" {
			t.Errorf("email-links called %s", op)
		}
		sent = append(sent, args)
		return []map[string]any{{"reason": "ok", "accountId": "self", "siteId": "s", "hostname": "h", "saved": true}}, nil
	}, "")
	if want := []map[string]any{{"accountId": "self", "siteId": "s", "hostname": "h"}}; err != nil || !reflect.DeepEqual(sent, want) {
		t.Errorf("email-links sent %v (%v), want %v", sent, err, want)
	}
	for _, args := range [][]string{
		{"email-links", "--account", "self", "--site", "s"},
		{"email-links", "--account", "self", "--hostname", "h"},
		{"email-links", "--site", "s", "--hostname", "h"},
		{"email-links", "--account", "self", "--site", "s", "--hostname", "h", "--rotate"},
		{"email-links", "--account", "self", "--site", "s", "--hostname", ""},
		{"email-links", "--account", "self", "--site", "s", "--hostname", "h", "--hostname", "h"},
		{"email-links", "--account", "self", "--site", "s", "--hostname", "h", "h"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	if !strings.Contains(usage, "\n  email-links --account ID --site ID --hostname HOST\n") {
		t.Error("the usage has no line for email-links")
	}
	const says = "Email-links sets the host an organization's email links open on: the site's production hostname or one of its live custom domains, never a test-- host."
	if !strings.Contains(strings.Join(strings.Fields(usage), " "), says) {
		t.Errorf("the usage does not say %q", says)
	}
}

// TestNewsletterReadsTheConsentFile: newsletter takes a site, an audience, a
// consent file and the state on or off. It reads the file before it calls
// anything, and sends its text as it is.
func TestNewsletterReadsTheConsentFile(t *testing.T) {
	command := func(file, state string) []string {
		return []string{"newsletter", "--site", "s1", "--audience", "aud-1", "--consent-file", file, "--state", state}
	}
	c, err := parseCommand(command("consent.txt", "on"))
	if err != nil || c.values["site"] != "s1" || c.values["audience"] != "aud-1" || c.values["consent-file"] != "consent.txt" || c.values["state"] != "on" {
		t.Fatalf("newsletter: %v %v", c, err)
	}
	for _, args := range [][]string{
		command("consent.txt", "maybe"),
		{"newsletter", "--site", "s1", "--audience", "aud-1", "--state", "on"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}

	c, err = parseCommand(command(filepath.Join(t.TempDir(), "none.txt"), "on"))
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	_, err = c.perform(t.Context(), func(context.Context, string, map[string]any) ([]map[string]any, error) {
		called++
		return nil, errors.New("unexpected call")
	}, "")
	if err == nil || err.Error() != "cannot read the consent file" || called != 0 {
		t.Errorf("a missing consent file: %v, after %d calls", err, called)
	}

	const sentence = "  Yes, email me news and offers. I can unsubscribe anytime.\n"
	file := filepath.Join(t.TempDir(), "consent.txt")
	if err := os.WriteFile(file, []byte(sentence), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"on", "off"} {
		c, err := parseCommand(command(file, state))
		if err != nil {
			t.Fatal(err)
		}
		var sent []map[string]any
		_, err = c.perform(t.Context(), func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			sent = append(sent, args)
			if op == "query newsletterForSite" {
				return nil, nil
			}
			return []map[string]any{{"saved": true, "newsletterId": "n-1", "revision": "2026-12-15T09:00:00.000001Z", "enabled": args["enabled"]}}, nil
		}, "")
		if err != nil || len(sent) != 2 || sent[1]["consentText"] != sentence || sent[1]["enabled"] != (state == "on") {
			t.Errorf("--state %s: sent %v: %v", state, sent, err)
		}
	}
}

// TestNewsletterTakesATestingAudience: newsletter takes --testing-audience, the
// list sign-ups on the site's testing address join, and sends it, normalized,
// only when it is given. An id that is not one is refused before any call.
func TestNewsletterTakesATestingAudience(t *testing.T) {
	if !strings.Contains(usage, "newsletter --site ID --audience ID --consent-file FILE --state on|off [--testing-audience ID]") {
		t.Error("the usage does not show --testing-audience")
	}
	file := filepath.Join(t.TempDir(), "consent.txt")
	if err := os.WriteFile(file, []byte("Yes, email me news and offers. I can unsubscribe anytime."), 0o600); err != nil {
		t.Fatal(err)
	}
	line := func(more ...string) []string {
		return append([]string{"newsletter", "--site", "s1", "--audience", "aud-1", "--consent-file", file, "--state", "on"}, more...)
	}
	// sent performs c and answers the arguments of its save.
	sent := func(t *testing.T, c command) (map[string]any, error) {
		t.Helper()
		var save map[string]any
		_, err := c.perform(t.Context(), func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			if op == "query newsletterForSite" {
				return nil, nil
			}
			save = args
			return []map[string]any{{"saved": true, "newsletterId": "n-1", "revision": "2026-12-15T09:00:00.000001Z", "enabled": true}}, nil
		}, "")
		return save, err
	}

	c, err := parseCommand(line("--testing-audience", "aud-t"))
	if err != nil || c.values["testing-audience"] != "aud-t" {
		t.Fatalf("newsletter --testing-audience: %v %v", c, err)
	}
	if save, err := sent(t, c); err != nil || save["testingAudienceId"] != "v1:campaigns:audience:aud-t" {
		t.Errorf("--testing-audience aud-t: saved %v: %v", save, err)
	}

	c, err = parseCommand(line())
	if err != nil {
		t.Fatal(err)
	}
	if save, err := sent(t, c); err != nil || save == nil {
		t.Errorf("no --testing-audience: saved %v: %v", save, err)
	} else if _, given := save["testingAudienceId"]; given {
		t.Errorf("no --testing-audience sent %v", save)
	}

	for _, args := range [][]string{line("--testing-audience"), line("--testing-audience", " "), line("--testing-audience", "a", "--testing-audience", "b")} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	c, err = parseCommand(line("--testing-audience", "x:y"))
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	_, err = c.perform(t.Context(), func(context.Context, string, map[string]any) ([]map[string]any, error) {
		called++
		return nil, errors.New("unexpected call")
	}, "")
	if err == nil || err.Error() != "expected an audience ID" || called != 0 {
		t.Errorf("--testing-audience x:y: %v, after %d calls", err, called)
	}
}

// TestEmailMoveTakesADryRunSwitch: email-move takes the account, the site and
// the people file, each once, and --dry-run alone, at most once and never with
// a value; the instance is sent the switch as it was parsed. The usage shows
// the command line and says what the command does.
func TestEmailMoveTakesADryRunSwitch(t *testing.T) {
	file := filepath.Join(t.TempDir(), "people.jsonl")
	if err := os.WriteFile(file, []byte(`{"email": "mover@example.test", "status": "subscribed", "joinedAt": "2026-11-02T10:00:00.123456Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	line := func(more ...string) []string {
		return append([]string{"email-move", "--account", "self", "--site", "s1", "--file", file}, more...)
	}
	for _, dryRun := range []bool{false, true} {
		args := line()
		if dryRun {
			args = line("--dry-run")
		}
		c, err := parseCommand(args)
		if err != nil || c.values["account"] != "self" || c.values["site"] != "s1" || c.values["file"] != file || (c.values["dry-run"] != "") != dryRun {
			t.Fatalf("%v: %v %v", args, c, err)
		}
		var sent []map[string]any
		_, err = c.perform(t.Context(), func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			if op != "builtin campaignMovePerson" {
				t.Errorf("email-move called %s", op)
			}
			sent = append(sent, args)
			return []map[string]any{{"outcome": "moved", "recipients": 1.0, "signups": 0.0, "consents": 0.0, "suppressions": 0.0, "runs": 0.0,
				"open": 0.0, "inDoubt": 0.0, "optOuts": 0.0, "differs": 0.0}}, nil
		}, "")
		if err != nil || len(sent) != 1 || sent[0]["dryRun"] != dryRun {
			t.Errorf("%v sent %v (%v), want one person, dryRun %v", args, sent, err, dryRun)
		}
	}
	for _, args := range [][]string{
		line("--dry-run=x"),
		line("--dry-run="),
		line("--dry-run", "--dry-run"),
		line("--dry-run", "x"),
		{"email-move", "--account", "self", "--site", "s1"},
		{"email-move", "--account", "self", "--site", "s1", "--file"},
		{"email-move", "--account", "self", "--file", file},
		{"email-move", "--site", "s1", "--file", file},
		line("--file", file),
		{"email-apply", "--account", "self", "--dir", "email", "--dry-run"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	if !strings.Contains(usage, "\n  email-move --account ID --site ID --file PEOPLE.jsonl [--dry-run]\n") {
		t.Error("the usage has no line for email-move")
	}
	const says = "Email-move moves the people of another instance's newsletter into a site's newsletter, one per line of the file, as that instance held them. The file must be readable by its owner alone. It prints counts only, and --dry-run writes nothing. Moving the same file again writes only what is missing."
	if !strings.Contains(strings.Join(strings.Fields(usage), " "), says) {
		t.Errorf("the usage does not say %q", says)
	}
}

// TestEmailMoveRefusesAFileOthersCanRead: a people file that another can read,
// a folder, and a file that is not there are each refused before any call to
// the instance.
func TestEmailMoveRefusesAFileOthersCanRead(t *testing.T) {
	dir := t.TempDir()
	readable := func(name string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(`{"email": "mover@example.test"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// A folder only its owner can open, so only being a folder refuses it.
	folder := filepath.Join(dir, "people")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	const private = "the people file must be a regular file readable by its owner alone (chmod 600)"
	for path, says := range map[string]string{
		readable("everyone.jsonl", 0o644): private,
		readable("group.jsonl", 0o640):    private,
		folder:                            private,
		filepath.Join(dir, "none.jsonl"):  "cannot read the people file",
	} {
		c, err := parseCommand([]string{"email-move", "--account", "self", "--site", "s1", "--file", path})
		if err != nil {
			t.Fatal(err)
		}
		called := 0
		_, err = c.perform(t.Context(), func(context.Context, string, map[string]any) ([]map[string]any, error) {
			called++
			return nil, errors.New("unexpected call")
		}, "")
		if err == nil || err.Error() != says || called != 0 {
			t.Errorf("--file %s: %v, after %d calls; want %q and no call", filepath.Base(path), err, called, says)
		}
	}
}

// TestEmailFeedbackReadsTheSecretFromTheEnvironment: the receiver's secret is
// never an argument. A command line that names one, or misses the account,
// subscription or topic, is refused without repeating it, and with no
// MEMQL_ACS_FEEDBACK_SECRET the command stops before it dials. Clearing takes
// no option and no secret. Both are in the usage.
func TestEmailFeedbackReadsTheSecretFromTheEnvironment(t *testing.T) {
	const topic = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/test/providers/Microsoft.Communication/CommunicationServices/test"
	for _, args := range [][]string{
		{"email-feedback", "--account", "self", "--subscription", "s", "--topic", topic, "--secret", "sentinel"},
		{"email-feedback", "--account", "self", "--subscription", "s"},
		{"email-feedback", "--account", "self", "--topic", topic},
		{"email-feedback", "--subscription", "s", "--topic", topic},
		{"email-feedback-clear", "--account", "sentinel"},
		{"email-feedback-clear", "sentinel"},
	} {
		if _, err := parseCommand(args); err == nil || strings.Contains(err.Error(), "sentinel") {
			t.Errorf("%v: %v, want a usage error that does not repeat them", args, err)
		}
	}
	c, err := parseCommand([]string{"email-feedback", "--account", "self", "--subscription", "s", "--topic", topic})
	if err != nil || c.values["account"] != "self" || c.values["subscription"] != "s" || c.values["topic"] != topic {
		t.Errorf("email-feedback parsed as %+v (%v)", c, err)
	}
	if _, err := parseCommand([]string{"email-feedback-clear"}); err != nil {
		t.Errorf("email-feedback-clear: %v", err)
	}
	t.Setenv("MEMQL_ENDPOINT", "127.0.0.1:1")
	t.Setenv("MEMQL_ACCESS_TOKEN", "fixture-operator-token")
	t.Setenv("MEMQL_CA_FILE", "")
	t.Setenv("MEMQL_ACS_FEEDBACK_SECRET", "")
	if err := os.Unsetenv("MEMQL_ACS_FEEDBACK_SECRET"); err != nil {
		t.Fatal(err)
	}
	err = run(t.Context(), []string{"email-feedback", "--account", "self", "--subscription", "s", "--topic", topic}, io.Discard)
	if err == nil || err.Error() != "set MEMQL_ACS_FEEDBACK_SECRET for this operation" {
		t.Errorf("with no secret in the environment the command answered %v, want set MEMQL_ACS_FEEDBACK_SECRET for this operation", err)
	}
	if _, needs := secretVariables["email-feedback-clear"]; needs {
		t.Error("clearing reads a secret")
	}
	for _, line := range []string{
		"email-feedback --account ID --subscription NAME --topic RESOURCE_ID",
		"email-feedback-clear",
	} {
		if !strings.Contains(usage, "\n  "+line+"\n") {
			t.Errorf("the usage has no line %q", line)
		}
	}
}

// TestPeopleCommandsAskForWhatTheyNeed: each command takes a person and a role
// by name, and works on the instance's main organization unless one is named.
func TestPeopleCommandsAskForWhatTheyNeed(t *testing.T) {
	for _, tc := range []struct {
		args []string
		ops  string // what it asks the instance first
	}{
		{[]string{"people"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}"},
		{[]string{"people", "--account", "client-1"}, "query currentUser {}, builtin accountAccess {client-1}, builtin myPermissions {}"},
		{[]string{"person-role", "--person", "ana@example.test", "--role", "member"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}"},
		{[]string{"person-role", "--person", "ana", "--role", "member", "--let-money-end"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}"},
		{[]string{"person-remove", "--person", "ana", "--account", "client-1"}, "query currentUser {}, builtin accountAccess {client-1}, builtin myPermissions {}"},
		{[]string{"person-remove", "--person", "ana", "--check"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}"},
		{[]string{"person-remove", "--person", "ana", "--revision", "r1"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}"},
		{[]string{"person-return", "--person", "ana", "--role", "Marketing"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}"},
		{[]string{"person-invite", "--email", "ana@example.test", "--role", "member", "--name", "Ana Example"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}, query searchUsers {}"},
		{[]string{"person-link", "--person", "ana@example.test"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}, query searchUsers {}, builtin myPermissions {}"},
		{[]string{"person-roles"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}"},
		{[]string{"person-roles", "--wholesale", "g1"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}, builtin grantSet {}"},
		{[]string{"owner-access", "--person", "ana@example.test", "--state", "off"}, "query currentUser {}, builtin accountAccess {self}, builtin myPermissions {}, query searchUsers {}"},
		{[]string{"my-access"}, "query currentUser {}, builtin myAccounts {}"},
	} {
		c, err := parseCommand(tc.args)
		if err != nil {
			t.Errorf("%v: %v", tc.args, err)
			continue
		}
		var asked []string
		_, err = c.perform(t.Context(), func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			account, _ := args["accountId"].(string)
			asked = append(asked, op+" {"+account+"}")
			if op == "query currentUser" {
				return []map[string]any{{"id": "me"}}, nil
			}
			return nil, errors.New("refused")
		}, "")
		if got := strings.Join(asked, ", "); err == nil || got != tc.ops {
			t.Errorf("%v asked %s (%v), want %s", tc.args, got, err, tc.ops)
		}
	}
	for _, args := range [][]string{
		{"person-role", "--person", "ana"}, {"person-role", "--role", "member"}, {"person-invite", "--email", "ana@example.test", "--role", "member", "--let-money-end"}, {"person-remove"}, {"person-return", "--person", "ana"}, {"person-return", "--role", "Marketing"}, {"person-link"},
		{"person-invite", "--email", "ana@example.test"}, {"person-invite", "--role", "member"}, {"my-access", "--account", "self"}, {"owner-access", "--person", "ana", "--state", "yes"}, {"people", "--person", "ana"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: taken", args)
		}
	}
}

// TestAPasskeyLinkIsPrintedOrRefusedInTheInstancesWords: only an answer with an
// address is a link. A refusal says why, or gives its reference.
func TestAPasskeyLinkIsPrintedOrRefusedInTheInstancesWords(t *testing.T) {
	const page = "https://os.example.test/identity/enroll#code=CODE"
	rows, err := linkResult(&memqlv1.IdentityAdminResult{Ok: true, EnrolmentUrl: page})
	if err != nil || len(rows) != 1 || rows[0]["link"] != page {
		t.Errorf("a link: %v, %v", rows, err)
	}
	for says, r := range map[string]*memqlv1.IdentityAdminResult{
		"the instance answered no link":                                   nil,
		"the instance answered no link ":                                  {Ok: true},
		"the instance refused: you can manage only people below yourself": {ErrorCode: 7, ErrorMessage: "you can manage only people below yourself", EnrolmentUrl: page},
		"reference ERR-0123456789abcdef0123456789abcdef":                  {ErrorCode: 13, ErrorId: "ERR-0123456789abcdef0123456789abcdef", ErrorMessage: "inner"},
	} {
		if rows, err := linkResult(r); err == nil || rows != nil || !strings.Contains(err.Error()+" ", says) {
			t.Errorf("%v answered %v, %v; want a refusal that says %q", r, rows, err, says)
		}
	}
}

// TestEmailPeopleWritesAFileOfItsOwnersAlone: an export is a new file nobody
// else can read, whatever the umask, and none is left when it fails.
func TestEmailPeopleWritesAFileOfItsOwnersAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "people.jsonl")
	answer := map[string]any{"reason": "ok", "audienceId": "a1", "name": "Letters", "next": "",
		"people": []any{map[string]any{"recipientId": "r1", "email": "ada@example.test", "stands": "confirmed"}}}
	var refused error
	call := func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return []map[string]any{answer}, refused
	}
	c, err := parseCommand([]string{"email-people", "--audience", "a1", "--file", path})
	if err != nil {
		t.Fatal(err)
	}
	printed, err := c.perform(t.Context(), call, "")
	if err != nil || strings.Contains(fmt.Sprint(printed), "ada@") || printed["file"] != path {
		t.Fatalf("printed %v, %v", printed, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the file is %v, %v; want 0600", info.Mode(), err)
	}
	if _, err := readPeople(path); err != nil {
		t.Errorf("the file is not one email-move would read: %v", err)
	}
	if _, err := c.perform(t.Context(), call, ""); err == nil || !strings.Contains(err.Error(), "already there") {
		t.Errorf("a second export over the first: %v", err)
	}
	refused = errors.New("refused")
	c.values["file"] = path + "2"
	if _, err := c.perform(t.Context(), call, ""); !errors.Is(err, refused) {
		t.Errorf("error = %v, want the refusal", err)
	}
	if _, err := os.Stat(path + "2"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed export left its file: %v", err)
	}
	for _, args := range [][]string{
		{"email-people"}, {"email-people", "--audience", "a1", "--count", "--file", "x"}, {"email-people", "--audience", "a1", "--count", "--stands", "pending"},
		{"email-people", "--audience", "a1", "--after", "two", "--file", "x"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, args := range [][]string{{"email-people", "--audience", "a1"}, {"email-people", "--audience", "a1", "--count"}, {"email-people", "--audience", "a1", "--stands", "pending", "--after", "two"}} {
		if _, err := parseCommand(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// TestNewsletterCommandsCallWhatTheyName: each command reaches its own
// operation with the options it was given, and none leaves a required one out.
func TestNewsletterCommandsCallWhatTheyName(t *testing.T) {
	refused := errors.New("refused")
	for _, c := range []struct {
		args []string
		name string
		want map[string]any
	}{
		{[]string{"email-test", "--template", "t1", "--sender", "s1", "--to", "me@example.test"}, "builtin campaignTestEmail",
			map[string]any{"templateId": "t1", "senderIdentityId": "s1", "to": "me@example.test"}},
		{[]string{"newsletter-send", "--template", "t1", "--audience", "a1", "--sender", "s1"}, "builtin campaignSendNewsletter",
			map[string]any{"templateId": "t1", "audienceId": "a1", "senderIdentityId": "s1"}},
		{[]string{"newsletter-send", "--template", "t1", "--audience", "a1", "--sender", "s1", "--confirm", "c1"}, "builtin campaignSendNewsletter",
			map[string]any{"templateId": "t1", "audienceId": "a1", "senderIdentityId": "s1", "confirm": "c1"}},
		{[]string{"email-add", "--audience", "a1", "--email", "ada@example.test"}, "builtin campaignAddPerson",
			map[string]any{"audienceId": "a1", "email": "ada@example.test"}},
		{[]string{"email-add", "--audience", "a1", "--email", "ada@example.test", "--name", "Ada"}, "builtin campaignAddPerson",
			map[string]any{"audienceId": "a1", "email": "ada@example.test", "displayName": "Ada"}},
		{[]string{"newsletter-send", "--track", "--template", "t1", "--audience", "a1", "--sender", "s1"}, "builtin campaignSendNewsletter",
			map[string]any{"templateId": "t1", "audienceId": "a1", "senderIdentityId": "s1", "track": true}},
		{[]string{"newsletter-status", "--id", "n1"}, "query journeyById", map[string]any{"journeyId": "n1"}},
		{[]string{"email-report", "--account", "self"}, "query templates", nil},
		{[]string{"email-report", "--account", "self", "--template", "t1"}, "query templateById", map[string]any{"templateId": "t1"}},
	} {
		parsed, err := parseCommand(c.args)
		if err != nil {
			t.Errorf("%v: %v", c.args, err)
			continue
		}
		var name string
		var got map[string]any
		_, err = parsed.perform(t.Context(), func(_ context.Context, called string, args map[string]any) ([]map[string]any, error) {
			name, got = called, args
			return nil, refused
		}, "")
		if !errors.Is(err, refused) || name != c.name || !maps.Equal(got, c.want) {
			t.Errorf("%v called %s %v (%v), want %s %v", c.args, name, got, err, c.name, c.want)
		}
	}
	for _, args := range [][]string{
		{"email-test", "--template", "t1", "--sender", "s1"}, {"newsletter-send", "--template", "t1", "--audience", "a1"},
		{"newsletter-send", "--template", "t1", "--audience", "a1", "--sender", "s1", "--confirm", ""}, {"newsletter-status"}, {"email-report"}, {"email-add", "--audience", "a1"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
}
