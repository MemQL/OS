// The entry of the browser tests: every test file, by name, then the run,
// whose results go to the harness that serves this page.
import { runAll } from "./harness";
// Counts history changes from the start, as the browser does.
import "./allowance";
import "./view.test";
import "./skin.test";
import "./plain.structure.test";
import "./plain.rules.test";
import "./plain.look.test";
import "./plain.behaviour.test";
import "./plain.lists.test";
import "./surround.test";
import "./measure.test";
import "./gate.test";
import "./flow.test";
import "./signin.test";
import "./addpasskey.test";
import "./firstowner.test";
import "./session.test";
import "./same-result.test";
import "./http.identity.test";
import "./http.passkey.test";
import "./http.views.test";
import "./shell.test";
import "./entry.test";
import "./api.test";
import "./home.test";
import "./generated.test";
import "./tracking.test";
import "./registration.test";
import "./placement.test";
import "./action-forms.test";
import "./sandbox.test";
import "./screens.test";
import "./signedin.test";
import "./welcome.rules.test";
import "./welcome.sim.test";
import "./welcome.doc.test";
import "./coverage.test";
import "./plain.select.test";
import "./look.test";
import "./palette.test";
import "./welcome.house.test";
import "./welcome.start.test";
import "./welcome.signedin.test";
import "./welcome.applied.test";
import "./preview.welcome.test";
import "./aftersignin.test";
import "./pickagain.test";
import "./pieces.shared.test";
import "./pieces.figures.test";

import "./data.test";
// Separate the heavy history suites with the renderer cases. A burst of
// pushState and go requests can exhaust the browser's navigation budget.
import "./guide.test";
import "./fields.test";

const results = await runAll();
await fetch("/result", {
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ results }),
});
import "./ownership.test";
// The welcome's views change no history: in their ten seconds, the window
// in which the browser counts the changes above comes to its end.
import "./welcome.views.test";
// Then the addresses' walks, reloads and returns, which first wait until
// the browser allows their history changes, should it not yet.
import "./address.test";
import "./addresses.test";
// Last: the kinds and pages of an app, walked by their addresses, in what
// the browser still allows after the addresses' changes.
import "./places.test";
// Then every screen inside the shell, Home first, which waits again
// until the browser allows the changes its walks make.
import "./workspace.test";
