import { test, same } from "./harness";
import { fakeApi, fakePorts, rows, settled } from "./fakes";
import { generatedRuntime } from "../src/flow/load-generated";
import { generatedFlow } from "../src/flow/generated";
import { PAUSE_MS } from "../src/flow/gate";
import apps from "../src/builtin/apps.json";

test("generated repository actions stay separate from automatic builds", async () => {
  const clock = fakePorts().clock;
  const effect = "Stop checking example/sample on main for all websites from the package.";
  const api = fakeApi({
    myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
    deployableInventory: rows({ records: [{ id: "web", label: "Site" }] }),
    deployableDetails: rows({ id: "web", sections: ["tracking", "source"] }),
    deployableSection: rows({
      id: "web", section: "tracking", revision: "original",
      records: [{ id: "archiveSource", label: "Archive source", note: effect }],
    }),
    deployableChange: rows({ id: "web", applied: "archiveSource" }),
  });
  const flow = generatedFlow(generatedRuntime, apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
  await settled();
  async function act(action: string, item?: string) {
    clock.advance(PAUSE_MS);
    await flow.act(action, {}, item);
  }
  await act("inspect", "web");
  await act("explore", "tracking");
  await act("choose", "automation");
  same(flow.state().step, "section", "no automatic build option in the connection");
  await act("choose", "archiveSource");
  same(flow.state().step, "review", "source action needs review");
  same(flow.state().facts?.effect, effect, "shows package scope");
  await act("apply");
  same(api.calls.filter((x) => x.startsWith("builtin deployableChange(")), [
    'builtin deployableChange(accountId: "self", siteId: "web", section: "tracking", operation: "archiveSource", revision: "original")',
  ], "scoped confirmation");
});
