package store

import (
	"context"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/catalogue"
)

func interfaceAccess(ctx context.Context, r discovery.Request, write bool) bool {
	s, ok := r.Engine.IntegrationByName(PluginName).(*service)
	if !ok {
		return false
	}
	account, err := fullAccount(r.Session.Account.AccountID)
	if err != nil {
		return false
	}
	_, failures, c, err := s.enter(ctx, account)
	return err == nil && failures.Err() == nil && (!write || c.mayWrite)
}

func init() {
	tasks := []discovery.Binding{}
	preferences := []string{"look", "kit", "density", "mode", "snoozedAt"}
	appearance := []string{"look", "draw", "density", "mayManage", "looks", "draws"}
	versions := []string{"screen", "label", "versions", "default", "chosen", "mine", "mayManage", "limit", "generated"}
	for _, action := range []struct {
		op, subject, intent, effect string
		inputs                      []string
		outputs                     []string
		manager                     bool
		affects                     []string
	}{
		{"interfaceLookRead", "preferences", "read", "Review your personal display preferences.", nil, preferences, false, nil},
		{"interfaceLookSet", "preferences", "edit", "Change your own look, density, brand or mode.", []string{"look", "kit", "density", "mode"}, preferences, false, []string{"interfaceLookRead", "interfaceViewRead"}},
		{"interfaceLookSnooze", "welcome", "snooze", "Remind you about appearance preferences later.", nil, preferences, false, []string{"interfaceLookRead"}},
		{"interfaceAppearanceRead", "account appearance", "read", "Review account defaults.", nil, appearance, false, nil},
		{"interfaceAppearanceSet", "account appearance", "edit", "Change the default appearance for this account.", []string{"look", "draw", "density"}, appearance, true, []string{"interfaceAppearanceRead", "interfaceViewRead"}},
		{"interfaceVersionList", "screen", "list", "Compare available versions of a catalogue screen.", []string{"screen"}, versions, false, nil},
		{"interfaceVersionGenerate", "screen", "generate", "Generate more versions within the screen limit.", []string{"screen", "count"}, versions, true, []string{"interfaceVersionList"}},
		{"interfaceOwnChoiceClear", "screen", "clear", "Use the account choice for this screen.", []string{"screen"}, versions, false, []string{"interfaceViewRead", "interfaceVersionList"}},
		{"interfaceOwnChoiceSet", "screen", "choose", "Choose a version for yourself.", []string{"screen", "versionId"}, versions, false, []string{"interfaceViewRead", "interfaceVersionList"}},
		{"interfaceVersionVote", "version", "vote", "Give feedback on an available version.", []string{"screen", "versionId", "value", "reason"}, versions, false, []string{"interfaceVersionList"}},
		{"interfaceDefaultSelect", "screen", "default", "Choose the version this account uses by default.", []string{"screen", "versionId"}, versions, true, []string{"interfaceViewRead", "interfaceVersionList"}},
	} {
		inputs := map[string]string{"accountId": discovery.Account}
		for _, name := range action.inputs {
			inputs[name] = discovery.Person
			if name == "versionId" {
				inputs[name] = discovery.Previous
			}
		}
		task := discovery.Binding{Operation: action.op, Channel: "builtin", Subject: action.subject, Intent: action.intent, Effect: action.effect, Shape: "one", Inputs: inputs, Outputs: action.outputs, Confirm: action.manager, Affects: action.affects}
		if _, needsScreen := inputs["screen"]; needsScreen {
			if action.op == "interfaceVersionList" {
				task.Variants = screenOptions
			} else {
				task.RequiresRecord = true
				inputs["screen"] = discovery.Fixed
				task.Variants = screenAction(action.op)
			}
		}
		if action.manager {
			task.Check = func(ctx context.Context, r discovery.Request) bool { return interfaceAccess(ctx, r, true) }
		}
		tasks = append(tasks, task)
	}
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "welcome", Title: "Review welcome preferences", Operations: "interfaceLookSaveWelcome", Check: func(ctx context.Context, r discovery.Request) bool { return interfaceAccess(ctx, r, false) }},
		{ID: "preview", Title: "Review an appearance suggestion", Operations: "interfaceLookPreview", Check: func(ctx context.Context, r discovery.Request) bool {
			s, ok := r.Engine.IntegrationByName(PluginName).(*service)
			account, err := fullAccount(r.Session.Account.AccountID)
			return ok && err == nil && s.canPreview(ctx, account)
		}},
	},
		ID: "interface", RecordType: "screen", ValidRecord: func(id string) bool { _, ok := catalogue.Screen(id); return ok }, Inspect: inspectScreen, Domain: "interface", Provider: PluginName, Name: "Interface", Purpose: "Manage appearance and screen choices.", Resource: "app:interface", Pages: ownPages,
		Check:    func(ctx context.Context, r discovery.Request) bool { return interfaceAccess(ctx, r, false) },
		Excluded: map[string]string{"interfaceGuide": "discovery infrastructure", "interfaceChanges": "discovery infrastructure", "myApps": "discovery infrastructure", "appForMe": "discovery infrastructure", "appDiscoveryGaps": "discovery infrastructure"}, Tasks: tasks})
}

func screenOptions(context.Context, discovery.Request) []discovery.Variant {
	var options []any
	for _, e := range catalogue.All() {
		options = append(options, e.Contents.Screen)
	}
	return []discovery.Variant{{Choices: map[string][]any{"screen": options}}}
}

type screenFacts struct{ mine, canGenerate bool }

func inspectScreen(ctx context.Context, r discovery.Request) any {
	s, ok := r.Engine.IntegrationByName(PluginName).(*service)
	if !ok {
		return nil
	}
	entry, ok := s.screens(r.Target.ID)
	if !ok {
		return nil
	}
	account, err := fullAccount(r.Session.Account.AccountID)
	if err != nil {
		return nil
	}
	ctx, failures, c, err := s.enter(ctx, account)
	if err != nil {
		return nil
	}
	st, err := s.load(ctx, c, entry)
	if err != nil || failures.Err() != nil || st.ownErr != nil || st.choiceErr != nil || len(st.versions) == 0 {
		return nil
	}
	return screenFacts{mine: st.mine != "" && st.has(st.mine), canGenerate: st.generated < limit && c.mayWrite}
}
func screenAction(op string) func(context.Context, discovery.Request) []discovery.Variant {
	return func(_ context.Context, r discovery.Request) []discovery.Variant {
		facts, ok := r.Facts.(screenFacts)
		if !ok || op == "interfaceOwnChoiceClear" && !facts.mine || op == "interfaceVersionGenerate" && !facts.canGenerate {
			return nil
		}
		v := discovery.Variant{Fixed: map[string]any{"screen": r.Target.ID}}
		if op == "interfaceVersionVote" {
			v.Choices = map[string][]any{"value": {"like", "dislike", "none"}}
		}
		return []discovery.Variant{v}
	}
}

// The person's and the account's appearance, the versions of a selected
// screen and the protected workflows are the app's own pages.
var ownPages = []discovery.Page{
	{ID: "look", Name: "Display preferences", Tasks: []string{"interfaceLookRead.read", "interfaceLookSet.edit"}},
	{ID: "welcome", Name: "Welcome preferences", Tasks: []string{"interfaceLookSnooze.snooze"}, Workflows: []string{"interface.welcome"}},
	{ID: "appearance", Name: "Account appearance", Tasks: []string{"interfaceAppearanceRead.read", "interfaceAppearanceSet.edit"}},
	{ID: "versions", Name: "Screen versions", Tasks: []string{"interfaceVersionList.list", "interfaceVersionGenerate.generate", "interfaceOwnChoiceSet.choose", "interfaceOwnChoiceClear.clear", "interfaceVersionVote.vote", "interfaceDefaultSelect.default"}},
	{ID: "preview", Name: "Appearance suggestion", Workflows: []string{"interface.preview"}},
}
