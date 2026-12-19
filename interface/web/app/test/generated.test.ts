import { test, same } from "./harness";
import { fakeApi, fakePorts, rows, settled } from "./fakes";
import { generatedFlow } from "../src/flow/generated";
import { PAUSE_MS } from "../src/flow/gate";
import apps from "../src/builtin/apps.json";

test("generated app rechecks scope and clears records on refusal", async () => {
  const clock = fakePorts().clock;
  const api = fakeApi({
    myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
    deployableInventory: rows({ records: [{ id: "one", label: "Example", note: "live" }] }),
    deployableDetails: rows({ id: "one", hostname: "example.test", status: "live", credentialId: "excluded" }),
    deployableHealth: rows({ id: "one", coverage: "Partial", summary: { windows: [{ interval: "day", totals: [], measures: [] }] } }),
  });
  const flow = generatedFlow(apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
  await settled();
  same(flow.state().step, "inventory", "list");
  clock.advance(PAUSE_MS);
  await flow.act("inspect", {}, "other");
  same(api.calls.length, 2, "unknown id ignored");
  await flow.act("inspect", {}, "one");
  same(flow.state().facts, { hostname: "example.test", status: "live" }, "declared fields only");
  clock.advance(PAUSE_MS);
  await flow.act("measure");
  same(flow.state().step, "statistics", "statistics");
  same(flow.state().pieces?.figures, { period: "day", rememberPeriod: true, periods: [{ id: "day", counters: [], series: [] }] }, "window adapter");
  same(flow.state().facts, { coverage: "Partial" }, "coverage");
  api.call = async () => ({ kind: "refused", code: "PermissionDenied", reference: "" });
  clock.advance(PAUSE_MS);
  await flow.act("reload");
  same(flow.state().step, "problem", "revoked");
  same(flow.state().facts, {}, "revocation dropped facts");
  same(flow.state().pieces, {}, "revocation dropped figures");
  same(flow.state().items, [], "revocation dropped records");
});
