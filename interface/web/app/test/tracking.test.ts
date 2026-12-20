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

test("hosted pipeline actions require the current tracking review in the same account", async () => {
  for (const [operation, outcome] of [
    ["runPipeline", "accepted"], ["rerunPipeline", "accepted"], ["cancelPipeline", "accepted"],
    ["cancelPipeline", "account change"], ["runPipeline", "unreachable"],
  ] as const) {
    let account = "self";
    const clock = fakePorts().clock;
    const note = "Review " + operation + " at the analyzed revision.";
    const api = fakeApi({
      myAccounts: () => rows({ sessionAccountId: account, accounts: [{ accountId: account }] }),
      deployableInventory: rows({ records: [{ id: "web", label: "Site" }] }),
      deployableDetails: rows({ id: "web", sections: ["tracking"] }),
      deployableSection: rows({
        id: "web", section: "tracking", revision: "reviewed",
        facts: [{ id: "status", label: "Hosted pipeline", note: "2 steps" }],
        records: [{ id: operation, label: "Pipeline action", note }],
      }),
      deployableChange: outcome === "unreachable" ? { kind: "unreachable" } : rows({ id: "web", applied: operation }),
    });
    const flow = generatedFlow(generatedRuntime, apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
    await settled();
    async function act(action: string, item?: string) {
      clock.advance(PAUSE_MS);
      await flow.act(action, {}, item);
    }
    const writes = () => api.calls.filter(x => x.startsWith("builtin deployableChange("));
    await act("inspect", "web");
    await act("explore", "tracking");
    await act("choose", "fact.status");
    await act("choose", operation === "cancelPipeline" ? "runPipeline" : "cancelPipeline");
    same(flow.state().step, "section", "only offered actions are eligible");
    await act("choose", operation);
    same(flow.state().facts?.effect, note, "server effect shown before confirmation");
    await act("cancel");
    same(flow.state().step, "section", "dismissed review returns to current status");
    same(writes(), [], "dismissing a review never cancels a job");
    await act("choose", operation);
    if (outcome === "account change") account = "other";
    await act("apply");
    same(flow.state().step, outcome === "accepted" ? "details" : "problem", "confirmed action result");
    await act("apply");
    same(writes(), outcome === "account change" ? [] : [
      'builtin deployableChange(accountId: "self", siteId: "web", section: "tracking", operation: "' + operation + '", revision: "reviewed")',
    ], "one exact confirmation, no automatic retry or cross-account write");
  }
});

test("connection recovery uses the generated section review without accepting credentials", async () => {
  const clock = fakePorts().clock;
  const effect = "Verify the repository before switching all websites to Backup.";
  const api = fakeApi({
    myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
    deployableInventory: rows({ records: [{ id: "web", label: "Site" }] }),
    deployableDetails: rows({ id: "web", sections: ["sourceConnection"] }),
    deployableSection: rows({
      id: "web", section: "sourceConnection", revision: "original",
      facts: [{ id: "0", label: "Current connection", note: "Unavailable" }],
      records: [{ id: "setConnection.2", label: "Use Backup", note: effect }],
    }),
    deployableChange: rows({ id: "web", applied: "setConnection.2" }),
  });
  const flow = generatedFlow(generatedRuntime, apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
  await settled();
  async function act(action: string, item?: string) {
    clock.advance(PAUSE_MS);
    await flow.act(action, { connection: "unreviewed" }, item);
  }
  await act("inspect", "web");
  await act("explore", "sourceConnection");
  await act("choose", "setConnection.1");
  same(flow.state().step, "section", "unknown choices are ignored");
  await act("choose", "setConnection.2");
  same(flow.state().step, "review", "recovery needs review");
  same(flow.state().facts?.effect, effect, "shows scope");
  await act("apply");
  same(api.calls.filter((x) => x.startsWith("builtin deployableChange(")), [
    'builtin deployableChange(accountId: "self", siteId: "web", section: "sourceConnection", operation: "setConnection.2", revision: "original")',
  ], "only the reviewed position and revision go back");
});
