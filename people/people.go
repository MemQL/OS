// Package people is a small app: through it a person sees the people, the groups
// and the open invitations of the company they work in, and changes them where
// their role allows it.
//
// It is a thin layer. The Engine keeps the people of every account, decides who
// may see and change them, and records each change. This app asks it as the
// person who calls, in the account of their session, and with no right of its
// own. It stores nothing.
package people

import (
	"embed"
	"errors"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"

	"github.com/MemQL/OS/internal/nodedb"
)

//go:embed *.memql memql.toml
var tree embed.FS

// pluginName names the plug-in and the app.
const pluginName = "people"

func init() {
	dsl.RegisterTree(pluginName, tree)
	memql.RegisterPlugin(pluginName, func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok || engine == nil {
			return nil, errors.New("people requires the instance engine")
		}
		provider := newProvider(engine)
		provider.db = nodedb.Of(p.BunDB)
		return provider, nil
	})
}
