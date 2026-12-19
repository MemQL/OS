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

test("generated sections bind confirmations to the reviewed action and never retry a write", async () => {
  const clock = fakePorts().clock;
  const api = fakeApi({
    myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
    deployableInventory: rows({ records: [{ id: "one", label: "Store" }] }),
    deployableDetails: rows({ id: "one", hostname: "shop.example", sections: ["release", "undeclared"] }),
    deployableSection: rows({
      id: "one",
      section: "release",
      revision: "r1",
      records: [{ id: "pause", label: "Take offline", note: "Visitors will lose access." }],
    }),
    deployableChange: rows({ id: "one", applied: "pause" }),
  });
  const flow = generatedFlow(apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
  await settled();
  async function act(action: string, item?: string) {
    clock.advance(PAUSE_MS);
    await flow.act(action, {}, item);
  }
  await act("inspect", "one");
  same(
    flow.state().items?.map((x) => x.id),
    ["release"],
    "only authorized described sections",
  );
  await act("explore", "release");
  await act("choose", "other");
  same(flow.state().step, "section", "ignore invented operation");
  await act("choose", "pause");
  same(flow.state().step, "review", "confirmation required");
  await act("cancel");
  same(flow.state().step, "section", "no write on cancel");
  await act("choose", "pause");
  await act("apply");
  await act("apply");
  same(flow.state().step, "details", "reread after change");
  const writes = api.calls.filter((x) => x.startsWith("builtin deployableChange("));
  same(writes.length, 1, "once");
  same(
    writes[0],
    'builtin deployableChange(accountId: "self", siteId: "one", section: "release", operation: "pause", revision: "r1")',
    "reviewed revision",
  );
});

test("generated editor carries only reviewed public settings", async () => {
  const clock = fakePorts().clock;
  const api = fakeApi({
    myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
    deployableInventory: rows({ records: [{ id: "one", label: "Store" }] }),
    deployableDetails: rows({ id: "one", sections: ["settings"] }),
    deployableSection: rows({
      id: "one",
      section: "settings",
      revision: "r1",
      records: [{ id: "configure", label: "Set public value", note: "Published immediately" }],
    }),
    deployableChange: rows({ id: "one", applied: "configure" }),
  });
  const flow = generatedFlow(apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
  await settled();
  async function act(action: string, item?: string, values: Record<string, string> = {}) {
    clock.advance(PAUSE_MS);
    await flow.act(action, values, item);
  }
  await act("inspect", "one");
  await act("explore", "settings");
  await act("choose", "configure");
  same(flow.state().step, "edit", "edit first");
  await act("prepare", undefined, { field: "bad key", entry: "bad value" });
  same(flow.state().step, "edit", "invalid value");
  await act("prepare", undefined, { field: "theme", entry: "dark" });
  same(flow.state().step, "review", "review before writing");
  await act("apply", undefined, { entry: "other" });
  same(
    api.calls.filter((x) => x.startsWith("builtin deployableChange(")),
    [
      'builtin deployableChange(accountId: "self", siteId: "one", section: "settings", operation: "configure", revision: "r1", field: "theme", entry: "dark")',
    ],
    "bound inputs",
  );
});
