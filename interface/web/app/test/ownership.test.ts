import { test, same, ok } from "./harness";
import { fakePorts, settled } from "./fakes";
import { acceptOwnerFlow } from "../src/flow/ownership";
import { ownershipStep, ownershipFlow } from "./ownership-reference";
import type { Ownership, Call } from "../src/flow/ownership";
import { destination } from "../src/flow/actions";
import { compileOwnership } from "../src/flow/owner-settings";
import type { Description, Task } from "../src/flow/destinations";
import { navigatorAt, described, catalogue, until } from "./signedin.test";

test("ownership uses only the server's current choice and reminder", () => {
  same(ownershipStep({ instance: true, choose: true }), "choose", "self managed");
  same(ownershipStep({ instance: true, choose: true, managed: true }), "managed", "client");
  same(ownershipStep({ instance: true, organization: true, reminder: true }), "reminder", "both");
  same(ownershipStep({ instance: true, organization: true, disabled: true }), "off", "disabled");
  same(ownershipStep({ instance: true, organization: true, pending: "instance" }), "pending", "pending");
  same(ownershipStep({ instance: true }), "instance", "technical only");
  same(ownershipStep({ organization: true }), "organization", "business only");
});

test("ownership remains available when reminders are disabled", async () => {
  const p = fakePorts(),
    requests: unknown[] = [];
  const flow = ownershipFlow(
    p.clock,
    async (body) => {
      requests.push(body);
      return {
        instance: true,
        organization: true,
        disabled: body.action === "disable",
        reminder: body.action === "enable",
      };
    },
    p.passkey,
    { instance: true, organization: true },
    () => {},
  );
  await flow.act("disable");
  same(flow.state().step, "disable", "confirm first");
  same(requests, [], "no implicit dismissal");
  p.clock.advance(600);
  await flow.act("confirm");
  same(flow.state().step, "off", "permanent opt out");
  p.clock.advance(600);
  await flow.act("enable");
  same(flow.state().step, "reminder", "show now");
  same(requests, [{ action: "disable" }, { action: "enable" }], "only preferences changed");
});

test("a handoff link must be explicitly accepted and verified", async () => {
  const p = fakePorts(),
    ops: unknown[] = [];
  const flow = acceptOwnerFlow(
    p.clock,
    async (body) => {
      ops.push(body.action);
      if (body.action === "review") return { scope: "organization", create: true };
      if (!body.credential) return { challenge: "challenge", options: { publicKey: {} }, create: true };
      return { accepted: true };
    },
    p.passkey,
    "sensitive",
    () => {},
  );
  await settled();
  same(ops, ["review"], "opening is read only");
  same(flow.state().step, "new", "new recipient");
  p.clock.advance(600);
  await flow.act("accept", { name: "Recipient" });
  same(flow.state().step, "accepted", "explicit acceptance");
  same(ops, ["review", "accept", "accept"], "review, challenge, verification");
  same(JSON.stringify(flow.state()).includes("sensitive"), false, "no proof in rendered state");
});

test("initial organization invitations are distinct from transfers", async () => {
  for (const [current, action, step] of [
    [{ instance: true, choose: true }, "business", "invite"],
    [{ instance: true, choose: true, deferred: true }, "business", "invite"],
    [{ instance: true, choose: true, managed: true }, "business", "bound"],
    [{ instance: true, organization: true }, "business", "transfer-organization"],
    [{ organization: true }, "business", "transfer-organization"],
    [{ instance: true, organization: true }, "technical", "transfer-instance"],
    [{ instance: true }, "technical", "transfer-instance"],
  ] as const) {
    const p = fakePorts();
    const requests: unknown[] = [];
    const flow = ownershipFlow(
      p.clock,
      async (body) => {
        requests.push(body);
        return current;
      },
      p.passkey,
      current,
      () => {},
    );
    await settled();
    p.clock.advance(600);
    await flow.act(action);
    same(flow.state().step, step, "invitation form");
    same(requests, [], "opening the form does not send an invitation");
  }
});

const ownerTask = (intent: string, subject = "ownership", address = false): Task => ({
  id: "ownership." + subject + "." + intent,
  intent,
  subject,
  channel: "identity",
  operation: "ownership",
  adapter: "ownerSettings",
  label: "Reviewed " + intent,
  effect: "Approved effect of " + intent + ".",
  shape: "one",
  outputs: ["instance", "organization"],
  confirm: ["assign", "claim", "transfer", "disable", "cancel"].includes(intent),
  inputs: address ? [{ name: "email", required: true, type: "email", source: "input", maxLength: 254 }] : [],
});
const offer = (...tasks: Task[]): Description => ({
  id: "identity",
  name: "Identity",
  purpose: "Manage settings.",
  tasks,
  workflows: [],
  revision: "version",
  ownerRevision: "position",
  ownerRoles: [
    { subject: "instance", label: "Instance Owner" },
    { subject: "organization", label: "Organization Owner" },
  ],
});
test("MI4 ownership groups one destination and compiles only the offer", () => {
  const assign = ownerTask("assign", "organization", true),
    claim = ownerTask("claim");
  const app = offer(assign, claim, ownerTask("defer"));
  same(
    destination(app, { app: "identity" })?.choices?.map((c) => c.label),
    ["Ownership"],
    "one group",
  );
  const plan = compileOwnership(app, { instance: true, choose: true, revision: "position" });
  same(
    plan.map((t) => t.label),
    ["Reviewed assign", "Reviewed claim", "Reviewed defer"],
    "reviewed labels",
  );
  same(plan[0]?.inputs?.length, 1, "self managed address");
  const bound = compileOwnership(offer(ownerTask("assign", "organization")), {
    instance: true,
    choose: true,
    managed: true,
    recipient: "sample@example.test",
    revision: "position",
  });
  same(bound[0]?.inputs, [], "installer controls recipient");
  same(
    destination(offer(), { app: "identity" })?.choices?.length,
    1,
    "settings remain available during the send cooldown",
  );
});
test("MI4 ownership rejects stale or unreviewed actions, fields and private inputs", () => {
  const claim = ownerTask("claim");
  for (const [app, state] of [
    [offer(claim), { revision: "moved" }],
    [{ ...offer(claim), ownerRoles: [] as NonNullable<Description["ownerRoles"]> }, {}],
    [offer({ ...claim, operation: "delete" }), {}],
    [offer({ ...claim, confirm: false }), {}],
    [offer({ ...claim, channel: "builtin" }), {}],
    [offer({ ...claim, intent: "accept" }), {}],
    [offer({ ...claim, inputs: [{ name: "proof", type: "string", source: "input", required: true }] }), {}],
    [offer(claim), { managed: true }],
    [offer(ownerTask("assign", "organization", true)), { managed: true, recipient: "bound@example.test" }],
    [offer(ownerTask("transfer", "organization", true)), {}],
    [offer(ownerTask("transfer", "instance", true)), {}],
    [offer(ownerTask("cancel", "organization")), {}],
    [offer(ownerTask("snooze")), {}],
  ] as const) {
    let denied = false;
    try {
      compileOwnership(app, { instance: true, choose: true, revision: "position", ...state });
    } catch {
      denied = true;
    }
    same(denied, true, "fail closed");
  }
});

function settingsAt(initial: Ownership, first: Description, command: Call) {
  const calls: Record<string, unknown>[] = [];
  let state = initial,
    app = first,
    allowed = true;
  const page = navigatorAt(
    {
      myApps: () => catalogue(allowed ? [app] : []),
      interfaceAppForMe: () => described(app, app.tasks),
    },
    async (body) => {
      calls.push(body);
      return body.action === "settings" ? { revision: app.ownerRevision, ...state } : command(body);
    },
  );
  return {
    ...page,
    calls,
    writes: () => calls.filter((c) => c.action !== "settings"),
    revoke() {
      allowed = false;
    },
    replace(next: Ownership, changed: Description) {
      state = next;
      app = changed;
    },
  };
}
test("MI4 Identity directory and Home use the same generated assignments, without fetching the authored view", async () => {
  const app = offer(ownerTask("transfer", "instance", true));
  app.ownerRoles![0]!.label = "Primary operator";
  const page = settingsAt({ instance: true, instanceName: "Operator" }, app, async () => undefined);
  try {
    await page.press("Identity");
    await page.press("Ownership");
    await page.at("ownership");
    ok(page.host.textContent?.includes("Primary operator"), "declaration label did not reach the drawing");
    ok(page.find("Reviewed transfer"), "missing action");
    ok(!page.find("Reviewed claim"), "unexpected action");
    await page.press("Back");
    await page.at("app");
    await page.press("Back");
    await page.at("home");
    await page.press("Settings · Ownership");
    await page.at("ownership");
    ok(page.find("Reviewed transfer"), "same authorized offer");
    same(page.writes(), [], "no side effects");
    same(page.reads.includes("identity/ownership"), false, "static settings");
  } finally {
    await page.stop();
  }
});
test("MI7 owner settings that could not load open on Try again, asked at an address of their own", async () => {
  const asked: string[] = [];
  const app = offer(ownerTask("transfer", "instance", true));
  const page = navigatorAt(
    { myApps: () => catalogue([app]), interfaceAppForMe: () => described(app, app.tasks) },
    async (body) => (body.action === "settings" ? { revision: app.ownerRevision, instance: true } : undefined),
    undefined,
    undefined,
    undefined,
    (address) => {
      if (address.startsWith("/ownership.js")) asked.push(address);
      return address === "/ownership.js" ? Promise.reject(new Error("offline")) : import(address);
    },
  );
  try {
    await page.press("Identity");
    await page.press("Ownership");
    await page.at("problem");
    await page.press("Try again");
    await page.at("ownership");
    ok(page.find("Reviewed transfer"), "the owner's offer");
    same(asked, ["/ownership.js", "/ownership.js?retry=1"], "the second load, at an address of its own");
  } finally {
    await page.stop();
  }
});
test("MI4 consent, cancel and revoke during review preserve the assignment", async () => {
  const page = settingsAt(
    { instance: true, choose: true },
    offer(ownerTask("claim"), ownerTask("defer")),
    async () => undefined,
  );
  try {
    await page.at("ownership");
    await page.press("Reviewed claim");
    await page.at("review");
    same(page.writes(), [], "claim was not consented to");
    await page.press("Cancel");
    await page.at("ownership");
    await page.press("Reviewed claim");
    await page.at("review");
    page.revoke();
    await page.press("Confirm both roles");
    await page.at("recovery");
    same(page.writes(), [], "no claim after revocation");
  } finally {
    await page.stop();
  }
});
test("MI4 a changed invitation cannot be cancelled by an old review", async () => {
  const cancel = ownerTask("cancel", "organization");
  const page = settingsAt(
    { instance: true, pending: "organization", recipient: "first@example.test" },
    offer(cancel),
    async () => undefined,
  );
  try {
    await page.press("Settings · Ownership");
    await page.at("ownership");
    await page.press("Reviewed cancel");
    await page.at("review");
    page.replace(
      { instance: true, pending: "organization", recipient: "second@example.test" },
      { ...offer(cancel), ownerRevision: "replacement" },
    );
    await page.press("Reviewed cancel");
    await page.at("recovery");
    same(page.writes(), [], "no cancel after replacement");
    ok(!page.host.textContent?.includes("@"), "recipient on stale screen");
  } finally {
    await page.stop();
  }
});
test("MI4 choose an address, validate, review, discard and recover without replaying a passkey request", async () => {
  const page = settingsAt(
    { instance: true, choose: true },
    offer(ownerTask("assign", "organization", true)),
    async (body) => (body.credential ? undefined : { challenge: "example", options: { publicKey: {} } }),
  );
  try {
    await page.at("ownership");
    await page.press("Reviewed assign");
    await page.at("edit");
    const field = () => page.host.querySelector<HTMLInputElement>('input[name="email"]')!;
    field().value = "bad";
    await page.press("Review");
    await until("validation", () => field().getAttribute("aria-invalid") === "true");
    field().value = "first@example.test";
    await page.press("Review");
    await page.at("review");
    await page.press("Cancel");
    await page.at("ownership");
    await page.press("Reviewed assign");
    await page.at("edit");
    same(field().value, "", "cancel clears email");
    field().value = "other@example.test";
    await page.press("Review");
    await page.at("review");
    ok(!JSON.stringify(history.state).includes("@"), "address in history");
    await page.press("Confirm and send");
    await page.at("recovery");
    await page.press("Check current settings");
    await page.at("ownership");
    same(
      page.writes().map((c) => [c.action, c.intent, c.expected, !!c.credential]),
      [
        ["invite", "assign", "position", false],
        ["invite", "assign", "position", true],
      ],
      "one explicit passkey ceremony",
    );
    same(page.ports.calls.filter((c) => c === "passkey.get").length, 1, "one assertion");
  } finally {
    await page.stop();
  }
});

test("MI4 rechecks permission after the passkey prompt before sending the invitation", async () => {
  const page = settingsAt(
    { instance: true, choose: true },
    offer(ownerTask("assign", "organization", true)),
    async () => ({ challenge: "example", options: { publicKey: {} } }),
  );
  try {
    page.ports.passkey.get = async () => {
      page.revoke();
      return { kind: "credential", credential: { id: "test" } };
    };
    await page.at("ownership");
    await page.press("Reviewed assign");
    await page.at("edit");
    page.host.querySelector<HTMLInputElement>('input[name="email"]')!.value = "person@example.test";
    await page.press("Review");
    await page.at("review");
    await page.press("Confirm and send");
    await until("device result", () => page.host.dataset.step === "recovery" || page.writes().length > 1);
    same(
      page.writes().map((c) => !!c.credential),
      [false],
      "permission lost during approval",
    );
  } finally {
    await page.stop();
  }
});
