package deployables

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/health"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// A report has five periods, which together are too long for some readers. One
// of them can be asked for, and nothing else of the answer changes with it.
func TestAReportOfOnePeriod(t *testing.T) { discoverytest.BothWays(t, testAReportOfOnePeriod) }

func testAReportOfOnePeriod(t *testing.T) {
	p, _ := withOneWebsite(t)
	report := visitorReport(t)
	p.health = func(_ context.Context, _, _, metric, _ string) (map[string]any, error) {
		out := map[string]any{"summary": report, "coverage": "All day.", "updated": "2026-01-02T03:00:00Z"}
		if strings.HasPrefix(metric, "history-") {
			// The imported history has these three.
			out["summary"] = health.Summary{Periods: []health.Window{{ID: "week"}, {ID: "month"}, {ID: "quarter"}}}
		}
		if metric == "views" {
			return map[string]any{"coverage": "No consented page views available."}, nil
		}
		return out, nil
	}
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	ask := func(metric, period any) (string, error) {
		args := map[string]any{"accountId": "self", "siteId": "web", "metric": metric}
		if period != nil {
			args["period"] = period
		}
		rows, err := p.inventoryCall("health")(helper, args, 0)
		if err != nil {
			return "", err
		}
		return string(rows[0].Payload), nil
	}
	split := func(text string) (map[string]any, []any) {
		var answer map[string]any
		if err := json.Unmarshal([]byte(text), &answer); err != nil {
			t.Fatal(err)
		}
		summary, _ := answer["summary"].(map[string]any)
		windows, _ := summary["windows"].([]any)
		delete(answer, "summary")
		return answer, windows
	}

	for _, metric := range []string{"visitors", "history-visitors"} {
		whole, err := ask(metric, nil)
		if err != nil {
			t.Fatal(err)
		}
		if same, err := ask(metric, ""); err != nil || same != whole {
			t.Errorf("%s with an empty period: %s %v", metric, same, err)
		}
		rest, windows := split(whole)
		for _, window := range windows {
			id := window.(map[string]any)["interval"]
			one, err := ask(metric, id)
			if err != nil {
				t.Fatal(metric, id, err)
			}
			if others, got := split(one); !reflect.DeepEqual(got, []any{window}) || !reflect.DeepEqual(others, rest) {
				t.Errorf("%s of %s: %s", metric, id, one)
			}
		}
		if metric == "visitors" && len(windows) != 5 {
			t.Fatalf("%d periods", len(windows))
		}
	}
	// Without a period it is the report as it was computed.
	data, _ := json.Marshal(report)
	if whole, _ := ask("visitors", nil); !strings.Contains(whole, `"summary":`+string(data)) {
		t.Errorf("the whole report is not as computed: %s", whole)
	}
	if len(report.Periods) != 5 {
		t.Error("asking for one period changed the report")
	}
	// No report, no periods to choose from.
	none, err := ask("views", nil)
	if one, again := ask("views", "week"); err != nil || again != nil || one != none {
		t.Errorf("a period of no report: %s %v", one, again)
	}

	// A period that is none is a wrong argument, as an impossible one is.
	for _, period := range []string{"year", "Day", "day,week"} {
		if _, err := ask("visitors", period); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("the period %q: %v", period, err)
		}
	}
	// Whoever may not ask at all is refused, whatever the period.
	for _, period := range []any{"week", "year", 7.0} {
		args := map[string]any{"accountId": "another", "siteId": "web", "metric": "visitors", "period": period}
		if _, err := p.inventoryCall("health")(helper, args, 0); !errors.Is(err, inventoryDenied) {
			t.Errorf("another account's report for the period %v: %v", period, err)
		}
	}
	// A period that is no text is refused, as a measure of that kind is.
	_, measure := ask(7.0, "week")
	for _, period := range []any{7.0, true, []any{"week"}} {
		if _, err := ask("visitors", period); !errors.Is(measure, memql.ErrInvalidArgument) || !errors.Is(err, measure) {
			t.Errorf("the period %v: %v, such a measure: %v", period, err, measure)
		}
	}
	// A report that cannot give the period asked for is a failure: neither an
	// empty list nor all of it.
	for name, summary := range map[string]any{
		"one without it":  health.Summary{Periods: []health.Window{{ID: "week"}}},
		"of another type": &report,
		"as a map":        map[string]any{"windows": []any{}},
	} {
		p.health = func(context.Context, string, string, string, string) (map[string]any, error) {
			return map[string]any{"summary": summary}, nil
		}
		if got, err := ask("visitors", "day"); err == nil || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, inventoryDenied) {
			t.Errorf("a report %s: %s %v", name, got, err)
		}
	}
	// The history has no such periods.
	for _, period := range []string{"day", "twelve-months"} {
		if _, err := ask("history-visitors", period); !errors.Is(err, memql.ErrInvalidArgument) || !strings.Contains(err.Error(), "period") {
			t.Errorf("the history of %s: %v", period, err)
		}
	}
}

// For one website the catalogue offers the period beside the measure, with its
// five choices, and it may be left out.
func TestThePeriodOfAReportIsOfferedWhereItsMeasureIs(t *testing.T) {
	p, _ := withOneWebsite(t)
	engine := p.engine.(*memql.MemQLEngine)
	if err := engine.RegisterIntegration(p); err != nil {
		t.Fatal(err)
	}
	// What a node does as it starts: who may do what is asked of its grants.
	grants, members := auth.InstalledGrantSource(), auth.InstalledMembershipSource()
	engine.InstallGrantResolution()
	t.Cleanup(func() {
		auth.SetGrantSource(grants)
		auth.SetMembershipSource(members)
	})
	answer, err := discovery.Read(through(ownersCall(map[string]any{"class": "assistant"}), theOwner), engine, "appForMe",
		map[string]any{"app": "deployables", "recordId": "web", "recordType": "website"})
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(answer.App.Tasks, func(task discovery.Task) bool { return task.Operation == "deployableHealth" })
	if at < 0 {
		t.Fatalf("no report is offered: %+v", answer.App.Tasks)
	}
	inputs := map[string]discovery.Input{}
	for _, in := range answer.App.Tasks[at].Inputs {
		inputs[in.Name] = in
	}
	period := inputs["period"]
	if period.Source != discovery.Person || period.Type != "string" || period.Required || period.Description == "" ||
		!reflect.DeepEqual(period.Choices, []any{"day", "week", "month", "quarter", "twelve-months"}) {
		t.Errorf("the period is offered as %+v", period)
	}
	// The choices hold for every measure, so the description says which of them
	// the imported history lacks.
	if !strings.HasSuffix(period.Description, " A historical report has week, month and quarter only.") {
		t.Errorf("the period is described as %q", period.Description)
	}
	if inputs["metric"].Source != discovery.Person || !inputs["metric"].Required {
		t.Errorf("the measure is offered as %+v", inputs["metric"])
	}
}
