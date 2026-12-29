import { test, same } from "./harness";
import { fakeApi, fakePorts, rows, settled } from "./fakes";
import { generatedFlow } from "../src/flow/generated";
import { generatedRuntime } from "../src/flow/load-generated";
import { PAUSE_MS } from "../src/flow/gate";
import apps from "../src/builtin/apps.json";

test("what a change says of itself stands on the page that is read again", async () => {
  const says = "It is off. Somebody who may put websites live turns it on.";
  for (const [message, want] of [
    [says, [{ id: ":said", label: "Bring website back", note: says, off: ["explore"] }, { id: "release", label: "Production and sandbox" }]],
    [undefined, [{ id: "release", label: "Production and sandbox" }]],
    [7, [{ id: "release", label: "Production and sandbox" }]],
  ] as const) {
    const clock = fakePorts().clock;
    const api = fakeApi({
      myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
      deployableInventory: rows({ records: [{ id: "one", label: "Site" }] }),
      deployableDetails: rows({ id: "one", hostname: "site.example", sections: ["release"] }),
      deployableSection: rows({ id: "one", section: "release", revision: "r1", records: [{ id: "bringBack", label: "Bring website back", note: "It comes back off." }] }),
      deployableChange: rows({ id: "one", applied: "bringBack", ...(message === undefined ? {} : { message }) }),
    });
    const flow = generatedFlow(generatedRuntime, apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
    await settled();
    const act = async (action: string, item?: string) => {
      clock.advance(PAUSE_MS);
      await flow.act(action, {}, item);
    };
    await act("inspect", "one");
    const release = flow.state().items![0]!;
    await act("explore", "release");
    await act("choose", "bringBack");
    await act("apply");
    same(flow.state().step, "details", "read again");
    same(flow.state().items, want.map((x) => (x.id === "release" ? release : x)), "what it says, and once");
    await act("reload");
    same(flow.state().items, [release], "gone when the page is read once more");
  }
});
