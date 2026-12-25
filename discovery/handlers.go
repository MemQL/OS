package discovery

import "github.com/MemQL/Engine/component/memql"

// These reviewed destinations include operations that have no generic
// binding. Pin the handler and authority for both kinds. A provider prefix
// alone is insufficient when one integration has several privileges.
var appHandlers = map[string]Endpoint{
	"branding/brandKitList":                     {"list", "read", "app:branding"},
	"branding/brandKitResolve":                  {"resolve", "read", "app:branding"},
	"branding/brandOutputList":                  {"listOutputs", "read", "app:branding"},
	"branding/brandOutputRead":                  {"readOutput", "read", "app:branding"},
	"branding/brandAssetRead":                   {"readAsset", "read", "app:branding"},
	"branding/brandKitSelectDefault":            {"selectDefault", "execute", "app:branding/manage"},
	"branding/brandKitDelete":                   {"delete", "execute", "app:branding/manage"},
	"branding/brandKitCreate":                   {"create", "execute", "app:branding/manage"},
	"branding/brandKitUpdate":                   {"update", "execute", "app:branding/manage"},
	"branding/brandKitSetPalette":               {"setPalette", "execute", "app:branding/manage"},
	"branding/brandAssetUpload":                 {"uploadAsset", "execute", "app:branding/manage"},
	"branding/brandAssetDelete":                 {"deleteAsset", "execute", "app:branding/manage"},
	"cluster/masterKeyReplacement":              {"status", "read", "app:cluster/master-key"},
	"email/emailSetConnection":                  {"setConnection", "execute", "app:email/connection"},
	"email/emailSetFeedbackReceiver":            {"setFeedbackReceiver", "execute", "app:email/connection"},
	"email/emailClearFeedbackReceiver":          {"clearFeedbackReceiver", "execute", "app:email/connection"},
	"pipelines/listPlatformRepositories":        {"listPlatformRepositories", "read", "app:pipelines"},
	"pipelines/sourceCredentialCreate":          {"sourceCredentialCreate", "execute", "app:pipelines/repositories"},
	"pipelines/sourceCredentialRevoke":          {"sourceCredentialRevoke", "execute", "app:pipelines/repositories"},
	"pipelines/packageRegisterSource":           {"registerSource", "execute", "app:pipelines/repositories"},
	"wholesale/wholesaleRevealApplicationField": {"revealApplicationField", "execute", "app:wholesale/reveal"},
	"wholesale/wholesaleSetSettings":            {"setWholesaleSettings", "execute", "app:wholesale/manage"},
	"interface/interfaceAppearanceRead":         {"appearanceRead", "execute", "app:interface"},
	"interface/interfaceAppearanceSet":          {"appearanceSet", "execute", "app:interface"},
	"interface/interfaceLookRead":               {"lookRead", "execute", "app:interface"},
	"interface/interfaceLookSet":                {"lookSet", "execute", "app:interface"},
	"interface/interfaceLookPreview":            {"lookPreview", "execute", "app:interface"},
	"interface/interfaceLookSnooze":             {"lookSnooze", "execute", "app:interface"},
	"interface/interfaceLookSaveWelcome":        {"lookSaveWelcome", "execute", "app:interface"},
	"interface/interfaceVersionList":            {"versionList", "execute", "app:interface"},
	"interface/interfaceOwnChoiceClear":         {"ownChoiceClear", "execute", "app:interface"},
	"interface/interfaceOwnChoiceSet":           {"ownChoiceSet", "execute", "app:interface"},
	"interface/interfaceVersionGenerate":        {"versionGenerate", "execute", "app:interface"},
	"interface/interfaceVersionVote":            {"versionVote", "execute", "app:interface"},
	"interface/interfaceDefaultSelect":          {"defaultSelect", "execute", "app:interface"},
}

// These reviewed builtins take no arguments at all.
var withoutArguments = map[string]bool{"pipelines/listPlatformRepositories": true, "email/emailClearFeedbackReceiver": true, "cluster/masterKeyReplacement": true}

func checkedHandler(a App, name string, f *memql.Function) bool {
	ep, ok := appHandlers[a.Domain+"/"+name]
	if ok && withoutArguments[a.Domain+"/"+name] {
		if !ep.matchesAuthority(a.Provider, f) || f.Name != name {
			return false
		}
		args := f.BuiltinArgs
		return args != nil && args.Profile == memql.BuiltinArgProfileNone && len(args.Fields) == 0 && args.StringKey == "" && (args.AdditionalProperties == nil || !*args.AdditionalProperties)
	}
	if ok {
		return f != nil && f.Name == name && ep.Matches(a.Provider, f)
	}
	switch a.Domain {
	case "branding", "cluster", "email", "interface", "pipelines", "wholesale":
		return f != nil && !f.IsBuiltin()
	}
	return true
}
