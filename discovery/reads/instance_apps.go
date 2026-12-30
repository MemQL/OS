package reads

// instance_apps.go -- which apps this instance has, for the Owner and Managers: the bundles that a
// license can name, whether each is on, what changes next, and how the last fetch of the license went.

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/license"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/ownersfile"
)

const instanceResource = "app:interface/instance"

const (
	stateOn      = "on"
	stateOff     = "off"
	stateUnknown = "unknown" // the first license had no time to come yet
)

type (
	answer struct {
		ByLicense bool     `json:"byLicense"`
		OnlyTells bool     `json:"onlyTells"`
		Apps      []bundle `json:"apps"`
		TimeZone  string   `json:"timeZone"`
		Unknown   []string `json:"unknown"`
		Fetch     *fetch   `json:"fetch"`
		// Download is where the Owner gets the records of a bundle as a file, in their own session.
		Download *download `json:"download"`
	}
	download struct {
		Path string   `json:"path"` // with the id of a bundle after it
		Says []string `json:"says"` // what is never in it
	}
	// bundle is what a license names, with the name of the app that it is called after.
	bundle struct {
		ID    string  `json:"id"`
		Name  string  `json:"name"`
		With  []named `json:"with"`
		State string  `json:"state"`
		Had   bool    `json:"had"`
		Next  *change `json:"next"`
	}
	named struct {
		App  string `json:"app"`
		Name string `json:"name"`
	}
	change struct {
		State string `json:"state"`
		From  string `json:"from"`
	}
	fetch struct {
		Went   bool   `json:"went"`
		Says   string `json:"says"`
		At     string `json:"at"`
		Worked string `json:"worked"`
	}
)

func init() {
	field := func(name, says string) discovery.OfferedField { return discovery.OfferedField{Name: name, Says: says} }
	discovery.Register(discovery.App{
		ID: "settings", Domain: "discovery", Provider: PluginName, Name: "Settings", Resource: instanceResource,
		Purpose:  "See which apps this instance has, and what changes next.",
		Excluded: map[string]string{"myApps": "discovery infrastructure", "appForMe": "discovery infrastructure", "appDiscoveryGaps": "discovery infrastructure"},
		Check:    func(ctx context.Context, r discovery.Request) bool { return mayRead(ctx, r.Engine) },
		Tasks: []discovery.Binding{{Channel: "builtin", Operation: "instanceApps", Endpoint: &discovery.Endpoint{Method: "instanceApps", Verb: auth.VerbRead, Resource: instanceResource},
			Subject: "app of this instance", Intent: "list", Effect: "See which apps this instance has now, and what its license changes next.", Shape: "one",
			Outputs: []string{"byLicense", "onlyTells", "apps", "timeZone", "unknown", "fetch", "download"},
			Offered: &discovery.Offered{Read: &discovery.OfferedRead{Fields: []discovery.OfferedField{
				field("byLicense", "Whether a license says which apps are here; when false, all are, and the rest says nothing."),
				field("onlyTells", "Whether this instance has every app whatever its license says, which is so while it is tried out."),
				field("apps", "Each app by license: with it come those in with; state is on, off or unknown; had when it was on before; next is its next change, or null."),
				field("timeZone", "The time zone in which a day in next begins."),
				field("unknown", "What the license names and this version of MemQL does not know, so that it opens nothing."),
				field("fetch", "How the last fetch of the license went, in says; at is when that was and worked when one last went well, in UTC."),
				field("download", "Where the Owner gets the records of an app as a file, which works only in their own session, so that it is null here."),
			}}},
		}},
	})
}

// mayRead asks in the instance's own account, wherever somebody works.
func mayRead(ctx context.Context, e *memql.MemQLEngine) bool {
	return discovery.Permitted(ctx, e, "self", "interface/instance")
}

func (p provider) instanceApps(ctx context.Context, args map[string]any) (any, error) {
	if len(args) > 0 {
		return nil, memql.ErrInvalidArgument
	}
	person, err := discovery.Admit(ctx, p.engine, PluginName, "instanceApps")
	if err != nil {
		return nil, err
	}
	var out answer
	err = discovery.Reads(ctx, func(ctx context.Context) error {
		if !mayRead(ctx, p.engine) {
			return memql.ErrCapabilityNotHeld
		}
		l, check, held := p.engine.InstanceLicense()
		var now time.Time
		if held {
			var err error
			if now, err = p.now(ctx); err != nil {
				return discovery.NotRead(err)
			}
		}
		out = instanceApps(l, check, held, now)
		if _, assistant := auth.AssistantSession(ctx); !assistant && discovery.InstanceOwnerIn(ctx, "self", person) {
			out.Download = &download{ownersfile.Path, ownersfile.NotHere()}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// instanceApps is what this instance has, by the license that this node goes by, if it has one.
func instanceApps(l license.License, check memql.LicenseCheck, held bool, now time.Time) answer {
	is := answer{ByLicense: auth.LicensorNamed(), OnlyTells: auth.LicensedAppsNow() == "*", Apps: []bundle{}, Unknown: []string{}}
	apps := map[string][]string{} // by bundle
	for app, of := range auth.Bundles() {
		apps[of] = append(apps[of], app)
	}
	var ahead []license.Stage
	if held {
		is.TimeZone = l.Zone
		stage, begun := l.StageAt(now)
		for _, one := range l.Stages {
			if !begun || one.From >= stage.From {
				for _, name := range one.Apps {
					if apps[name] == nil && !slices.Contains(is.Unknown, name) {
						is.Unknown = append(is.Unknown, name)
					}
				}
			}
			if !begun || one.From > stage.From {
				ahead = append(ahead, one)
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(apps)) {
		of := slices.Sorted(slices.Values(apps[id]))
		b := bundle{ID: id, Name: nameOf(id), With: []named{}, State: stateOff, Had: auth.AppEnded(of[0])}
		for _, app := range of {
			if app != id {
				b.With = append(b.With, named{app, nameOf(app)})
			}
		}
		switch auth.AppNow(of[0]) {
		case auth.AppOn:
			b.State = stateOn
		case auth.AppUndecided:
			b.State = stateUnknown
		}
		if !is.OnlyTells && b.State != stateUnknown {
			for _, stage := range ahead {
				if then := stateIn(stage, id); then != b.State {
					b.Next = &change{then, stage.From}
					break
				}
			}
		}
		is.Apps = append(is.Apps, b)
	}
	if is.ByLicense {
		is.Fetch = &fetch{Went: check.Outcome == memql.LicenseFetched, Says: howItWent(check.Outcome), At: inUTC(check.At), Worked: inUTC(check.FetchedAt)}
	}
	return is
}

func stateIn(stage license.Stage, bundle string) string {
	if slices.Contains(stage.Apps, bundle) {
		return stateOn
	}
	return stateOff
}

func nameOf(app string) string {
	name, _ := discovery.AppName(app)
	return name
}

func howItWent(outcome string) string {
	switch outcome {
	case "":
		return "The license was not asked for yet."
	case memql.LicenseFetched:
		return "The license was fetched."
	case memql.LicenseUnreachable:
		return "The licensor did not answer. This instance goes by the license that it has."
	case memql.LicenseRefused:
		return "The licensor answered without a license. This instance goes by the one that it has."
	case memql.LicenseOlder:
		return "The licensor sent an older license. This instance goes by the newer one that it has."
	}
	return "What the licensor sent is no license for this instance, which goes by the one that it has."
}

func inUTC(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}
