//go:build live

package live

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
)

func formVersion(t *testing.T, ctx context.Context, person *livePerson, target fm, task string) string {
	t.Helper()
	offer := discovered(t, ctx, person, target)[task]
	if !offer.Confirm {
		t.Fatal("form must be reviewed", task)
	}
	for _, f := range offer.Inputs {
		if f.Name == "expectedVersion" && f.Source == "fixed" {
			if v, ok := f.Value.(string); ok && v != "" {
				return v
			}
		}
	}
	t.Fatal("missing fixed version", task)
	return ""
}

func TestReviewedFormsLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "reviewed forms"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	apiNode, apiHTTP, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	base := fm{"app": "campaigns"}
	target := fm{"app": "campaigns", "recordId": "sample", "recordType": "audience"}
	concept, err := apiNode.Engine().Concepts().Get("v1:campaigns:audience")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := concept.DefinitionSchema()
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]struct {
			Description string
			MaxLength   int
		}
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	checkAudience := func(target fm, action string) {
		t.Helper()
		task := discovered(t, ctx, owner, target)["campaignSaveAudience."+action]
		for _, in := range task.Inputs {
			if in.Name != "name" {
				continue
			}
			field := schema.Properties[in.Name]
			if in.Source != "input" || field.Description == "" || !strings.Contains(in.Description, field.Description) || in.MaxLength != field.MaxLength {
				t.Errorf("%s did not inherit the installed audience name declaration", action)
			}
			return
		}
		t.Fatal("missing audience name", action)
	}
	checkAudience(base, "create")
	version := func() string { return formVersion(t, ctx, owner, target, "campaignSaveAudience.edit") }
	create := formVersion(t, ctx, owner, base, "campaignSaveAudience.create")
	if create != "new" {
		t.Fatal("create cannot update")
	}
	write := func(expected, name string, ok bool) {
		t.Helper()
		text, _ := json.Marshal(name)
		statement := "builtin campaignSaveAudience(accountId: \"self\", audienceId: \"sample\", name: " + string(text) + ", description: \"Line one\\nLine two\", confirmation: \"required\", status: \"active\", expectedVersion: \"" + expected + "\")"
		result, err := owner.queries.ExecuteNamed(ctx, "campaignSaveAudience", statement)
		if (err == nil) != ok {
			t.Fatalf("unexpected save outcome %v", err)
		}
		if ok && (len(result.Rows()) != 1 || result.Rows()[0]["saved"] != true || result.Rows()[0]["audienceId"] != "sample") {
			t.Fatal("bad receipt")
		}
	}
	original := "News \"of the week\" · café"
	write(create, original, true)
	checkAudience(target, "edit")
	stale := version()
	if len(stale) != 64 {
		t.Fatal("missing snapshot")
	}
	write(create, "Duplicate", false)
	if version() != stale {
		t.Fatal("create overwrote the record")
	}
	row := owner.mustRows(t, ctx, "audienceById", call(t, "query audienceById", fm{"audienceId": "sample"}))[0]
	if row["description"] != "Line one\nLine two" || row["name"] != original {
		t.Fatal("human text did not round trip")
	}
	write(stale, "Fresh", true)
	if version() == stale {
		t.Fatal("stale version")
	}
	write(stale, "Old form", false)
	if !strings.Contains(discoveryRead(t, ctx, owner, "appForMe", target), "campaignSaveAudience.edit") {
		t.Fatal("lost return route")
	}
	row = owner.mustRows(t, ctx, "audienceById", call(t, "query audienceById", fm{"audienceId": "sample"}))[0]
	if row["name"] != "Fresh" {
		t.Fatal("concurrent changes were lost")
	}
	if os.Getenv("BROWSER") != "" {
		_, sites, _ := startSourceTestNode(t, ctx, "sites")
		interfaceBrowser(t, ctx, sites, apiHTTP, owner.token, "forms", "test/forms.live.ts")
	}
}
