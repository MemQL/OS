// MI6 coverage: each offered task can be completed, and only through a
// reviewed signature. Most cases call the directory directly and spend none
// of the browser's history budget. Two cases go through the page.
import { test, ok, same } from "./harness";
import { fakeApi, rows, type ApiAnswer } from "./fakes";
import { appOffer, catalogue, described, fieldInput, listTask, navigatorAt, summary, until } from "./signedin.test";
import { openTask } from "../src/flow/directory";
import { formProblems } from "../src/flow/forms";
import { render } from "../src/http/api";
import type { Drawing } from "../src/draw/way";
import type { EditorHost } from "../src/flow/editor";
import type { Description, Page, Target, Task } from "../src/flow/destinations";
import type { ApiOutcome } from "../src/ports";
import type { Step } from "../src/view";

const revision = "b".repeat(64);
type Drawn = { step: Step; values: Record<string, string>; act: (action: string, values: Record<string, string>) => void };

// A host with the navigation's contract and none of its history. offered
// gives the tasks and workflows each fresh description holds.
function direct(
  target: Target,
  page: Page,
  offered: () => { tasks: object[]; workflows?: object[] },
  answers: Record<string, ApiAnswer> = {},
  host: Partial<EditorHost> = {},
) {
  const api = fakeApi(answers);
  const describe = (): Description => {
    const now = offered();
    return {
      id: target.app,
      name: target.app,
      purpose: "Test.",
      revision,
      tasks: now.tasks as Task[],
      workflows: (now.workflows ?? []) as Description["workflows"],
    };
  };
  const drawn: Drawn[] = [];
  const events: string[] = [];
  let exited: { record?: Target; message?: string } | undefined;
  const h: EditorHost = {
    api,
    target,
    offer: describe(),
    drafts: new Map(),
    validate: formProblems,
    live: () => true,
    offline: () => false,
    invalidate: () => void events.push("invalidate"),
    authorized: async () => true,
    describe: async () => describe(),
    draw: (step, _values, values, act) => {
      drawn.push({ step, values, act });
      return {} as Drawing;
    },
    next: () => {},
    back: () => void events.push("back"),
    exit: (record, message) => {
      exited = { record, message };
    },
    reload: () => {},
    reset: () => void events.push("reset"),
    ...host,
  };
  return {
    api,
    events,
    exited: () => exited,
    open: () => openTask(h, page, new AbortController().signal),
    last: () => drawn.at(-1)!,
    count: () => drawn.length,
  };
}
const shown = (d: Drawn) => Object.values(d.values).join(" | ");
const labels = (d: Drawn) => (d.step.facts ?? []).map((f) => f.label).join(" | ");
const refusal: ApiOutcome = { kind: "refused", code: "PermissionDenied", reference: "" };

const fleetApp = summary("fleet", "Fleet");
const machineList = {
  ...appOffer("fleetMachines", "machine", "list", "machines", [], "builtin", "many"),
  effect: "List machines.",
};
const pausedInput = (value: boolean) => ({ name: "paused", source: "fixed", required: true, type: "bool", value });
const machineChange = (operation: string, intent: string, more: object[] = []) => ({
  ...appOffer(operation, "machine", intent, "ok", [fieldInput("id", "record"), ...more]),
  confirm: operation !== "fleetPause",
  effect: "Change this machine.",
});
const machineAt = (change: { id: string }, recordType = "machine"): Target => ({
  app: "fleet",
  subject: "machine",
  list: "fleetMachines.list",
  record: { recordId: "mine", recordType },
  recordLabel: "Lab",
  task: change.id,
});
const taskPage = (title: string): Page => ({ step: "task", title, path: "Home / Apps / Fleet" });
const machineCases: [string, string, object[], object, string][] = [
  ["fleetPause", "pause", [pausedInput(true)], { id: "mine", paused: true }, "Lab paused."],
  ["fleetPause", "resume", [pausedInput(false)], { id: "mine", paused: false }, "Lab resumed."],
  ["fleetPrivate", "private", [], { id: "mine" }, "Lab is private."],
  ["fleetRevoke", "revoke", [], { id: "mine" }, "Lab revoked."],
  ["fleetManageRevoke", "revoke", [], { id: "mine" }, "Lab revoked."],
];
for (const [operation, intent, more, sent, message] of machineCases)
  test("MI6 coverage " + operation + " " + intent + " runs once after confirmation", async () => {
    const change = machineChange(operation, intent, more);
    const p = direct(machineAt(change), taskPage(intent), () => ({ tasks: [machineList, change] }), {
      [operation]: rows({ ok: true }),
    });
    ok(await p.open(), "no reviewed step");
    same(p.last().step.id, "review", "no review");
    same(p.last().step.lead, "Change this machine.", "missing effect");
    ok(shown(p.last()).includes("Lab"), "missing record");
    same(p.api.calls.length, 0, "write before confirmation");
    p.last().act("confirm", {});
    await until("exit", () => !!p.exited());
    same(p.api.calls, [render("builtin", operation, sent as Record<string, string | boolean>)], "unexpected operands");
    const leaves = intent === "revoke";
    same(
      p.exited(),
      {
        record: leaves
          ? { app: "fleet", subject: "machine", list: "fleetMachines.list" }
          : { app: "fleet", subject: "machine", list: "fleetMachines.list", record: { recordId: "mine", recordType: "machine" }, recordLabel: "Lab" },
        message,
      },
      "return target",
    );
  });

// Each of these differs from a reviewed signature in one way.
const unreviewed: [string, object, string?][] = [
  ["a person input", machineChange("fleetRevoke", "revoke", [fieldInput("reason")])],
  ["an extra fixed value", machineChange("fleetRevoke", "revoke", [pausedInput(true)])],
  ["a fixed text with a space", machineChange("fleetRevoke", "revoke", [fieldInput("note", "fixed", true, { value: "x y" })])],
  ["an extra output", { ...machineChange("fleetRevoke", "revoke"), outputs: ["ok", "agent"] }],
  ["no confirmation", { ...machineChange("fleetRevoke", "revoke"), confirm: false }],
  ["a confirmation added to pause", { ...machineChange("fleetPause", "pause", [pausedInput(true)]), confirm: true }],
  ["pause that resumes", machineChange("fleetPause", "pause", [pausedInput(false)])],
  ["resume as text", machineChange("fleetPause", "resume", [fieldInput("paused", "fixed", true, { value: "false" })])],
  ["another intent", machineChange("fleetRevoke", "remove")],
  ["an adapter", { ...machineChange("fleetRevoke", "revoke"), adapter: "machine" }],
  ["another record kind", machineChange("fleetRevoke", "revoke"), "kit"],
  ["an unnamed person input", machineChange("fleetRevoke", "revoke", [{ name: "", source: "input", type: "string", required: false }])],
];
for (const [what, change, recordType] of unreviewed)
  test("MI6 coverage a machine change with " + what + " stays a preview", async () => {
    const p = direct(machineAt(change as { id: string }, recordType), taskPage("Revoke"), () => ({
      tasks: [machineList, change],
    }));
    ok(!(await p.open()), "unreviewed signature offered a confirmation");
    same(p.count(), 0, "drawn");
    same(p.api.calls.length, 0, "unreviewed call");
  });

test("MI6 coverage a machine change rechecks access at confirmation and checks its receipt", async () => {
  const change = machineChange("fleetRevoke", "revoke");
  for (const [what, answer, lose, end, writes] of [
    ["withdrawn", rows({ ok: true }), true, "reset", 0],
    ["unconfirmed", rows({ ok: false }), false, "problem", 1],
    ["refused", refusal, false, "reset", 1],
  ] as const) {
    let permit = true;
    const p = direct(
      machineAt(change),
      taskPage("Revoke"),
      () => ({ tasks: permit ? [machineList, change] : [machineList] }),
      { fleetRevoke: answer },
    );
    ok(await p.open(), "no reviewed step");
    permit = !lose;
    p.last().act("confirm", {});
    await until(what, () => (end === "reset" ? p.events.includes("reset") : p.last().step.id === "problem"));
    same(p.api.calls.length, writes, what + ": unexpected write count");
    ok(!p.exited(), what + ": unconfirmed change reported");
  }
});

const journeyList = { ...listTask, id: "journeys.list", operation: "journeys", subject: "journey", effect: "List journeys." };
const journeyAt = "2026-12-20T17:00:00.123456789Z";
const journeyChange = (intent: string, action = intent, at = journeyAt) => ({
  ...appOffer("campaignSetJourneyState", "journey", intent, "journeyId status saved revision", [
    fieldInput("journeyId", "record"),
    fieldInput("action", "fixed", true, { value: action }),
    fieldInput("expectedRevision", "fixed", true, { value: at }),
  ]),
  confirm: true,
  effect: "Change this journey.",
});
const journeyTarget = (change: { id: string }): Target => ({
  app: "campaigns",
  subject: "journey",
  list: "journeys.list",
  record: { recordId: "welcome", recordType: "journey" },
  recordLabel: "Welcome",
  task: change.id,
});
for (const [intent, status, message] of [
  ["activate", "active", "Welcome activated."],
  ["pause", "paused", "Welcome paused."],
  ["archive", "archived", "Welcome archived."],
  ["pause", "active", ""],
] as const)
  test("MI6 coverage journey " + intent + " binds its revision and checks the state " + status, async () => {
    const change = journeyChange(intent);
    const p = direct(journeyTarget(change), taskPage(intent), () => ({ tasks: [journeyList, change] }), {
      campaignSetJourneyState: rows({ journeyId: "v1:campaigns:journey:welcome", status, saved: true, revision: journeyAt }),
    });
    ok(await p.open(), "no reviewed step");
    same(p.last().step.id, "review", "no review");
    p.last().act("confirm", {});
    await until("result", () => !!p.exited() || p.last().step.id === "problem");
    same(
      p.api.calls,
      [render("builtin", "campaignSetJourneyState", { journeyId: "welcome", action: intent, expectedRevision: journeyAt })],
      "unexpected operands",
    );
    if (!message) return same(p.last().step.id, "problem", "unchecked state");
    same(p.exited()?.message, message, "message");
    same(!p.exited()?.record?.record, intent === "archive", "archive returns to the list");
  });
for (const [what, change] of [
  ["an action that differs from its intent", journeyChange("pause", "archive")],
  ["a revision that is not an instant", journeyChange("pause", "pause", "yesterday")],
  ["an unknown state", journeyChange("restart")],
] as const)
  test("MI6 coverage a journey change with " + what + " stays a preview", async () => {
    const p = direct(journeyTarget(change), taskPage("Pause"), () => ({ tasks: [journeyList, change] }));
    ok(!(await p.open()), "unreviewed journey change offered");
    same(p.api.calls.length, 0, "unreviewed call");
  });

const pairing = { id: "fleet.pair", title: "Pair a machine with a one-use code" };
const pairTarget: Target = { app: "fleet", protected: true, task: "fleet.pair" };
const workflowPage: Page = { step: "workflow", title: pairing.title, path: "Home / Apps / Fleet / Protected workflows" };
for (const [answer, end] of [
  [rows({ code: "ABCD2345" }), "code"],
  [rows({ code: "not a code" }), "problem"],
  [rows({ code: "ABCD2345", extra: "x" }), "code"],
  [refusal, "reset"],
] as const)
  test("MI6 coverage pairing issues one code only when asked " + end + " " + JSON.stringify(answer), async () => {
    const p = direct(pairTarget, workflowPage, () => ({ tasks: [machineList], workflows: [pairing] }), {
      fleetPairCode: answer,
    });
    ok(await p.open(), "no pairing step");
    same(p.last().step.id, "pair", "no pairing step");
    ok(String(p.last().step.lead).includes("10 minutes"), "missing lifetime");
    same(p.api.calls.length, 0, "code before request");
    p.last().act("code", {});
    await until(end, () => (end === "reset" ? p.events.includes("reset") : p.last().step.id === end));
    same(p.api.calls, [render("builtin", "fleetPairCode")], "one request without operands");
    if (end !== "code") return ok(!shown(p.last()).includes("not a code"), "malformed code shown");
    same(shown(p.last()), "ABCD2345", "only the code");
    p.last().act("done", {});
    same(p.exited(), { record: undefined, message: undefined }, "Done leaves the code");
  });
test("MI6 coverage pairing rechecks the workflow before issuing a code", async () => {
  let permit = true;
  const p = direct(pairTarget, workflowPage, () => ({ tasks: [machineList], workflows: permit ? [pairing] : [] }), {
    fleetPairCode: rows({ code: "ABCD2345" }),
  });
  ok(await p.open(), "no pairing step");
  permit = false;
  p.last().act("code", {});
  await until("reset", () => p.events.includes("reset"));
  same(p.api.calls.length, 0, "code after the workflow was withdrawn");
});
test("MI6 coverage pairing applies to the Fleet workflow only", async () => {
  for (const target of [
    { ...pairTarget, app: "campaigns" },
    { ...pairTarget, task: "fleet.share" },
    { ...pairTarget, record: { recordId: "mine", recordType: "machine" } },
  ]) {
    const p = direct(target, workflowPage, () => ({ tasks: [machineList], workflows: [pairing] }));
    ok(!(await p.open()), "unexpected pairing step " + JSON.stringify(target));
    same(p.api.calls.length, 0, "call");
  }
});

// Discovery names an adapter by its app and marks the channel as an adapter.
const settingsRead = {
  ...appOffer("fleetSettings", "fleet settings", "read", "settings", [], "adapter"),
  adapter: "fleet.settings",
  effect: "Review model assignments and limits.",
};
test("MI6 coverage Fleet settings show models by size and the known limits only", async () => {
  const p = direct(
    { app: "fleet", subject: "fleet settings", task: settingsRead.id },
    taskPage("View fleet settings"),
    () => ({ tasks: [machineList, settingsRead] }),
    {
      fleetSettings: rows({
        settings: { models: { small: ["qwen3.5:4b-q4_K_M"] }, perPerson: 20, answerWithin: 120, receiptsFor: 2592000, hidden: 7 },
      }),
    },
  );
  ok(await p.open(), "no read");
  same(p.last().step.id, "details", "no details");
  same(labels(p.last()), "Small models | Medium models | Large models | Per person | Answer within | Receipts for", "labels");
  same(shown(p.last()), "qwen3.5:4b-q4_K_M | None | None | 20 | 2 minutes | 30 days", "values");
  same(p.api.calls, [render("builtin", "fleetSettings")], "a read without operands");
});
for (const [what, task] of [
  ["a change", { ...settingsRead, intent: "models", id: "fleetSettings.models" }],
  ["another adapter", { ...settingsRead, adapter: "fleet.machine" }],
  ["the adapter's bare name", { ...settingsRead, adapter: "settings" }],
  ["a builtin channel", { ...settingsRead, channel: "builtin" }],
  ["operands", { ...settingsRead, inputs: [fieldInput("models", "adapter", false)] }],
] as const)
  test("MI6 coverage Fleet settings with " + what + " stay a preview", async () => {
    const p = direct({ app: "fleet", subject: "fleet settings", task: task.id }, taskPage("Settings"), () => ({
      tasks: [machineList, task],
    }));
    ok(!(await p.open()), "unreviewed settings task handled");
    same(p.api.calls.length, 0, "call");
  });

const counts = (more: object[] = [fieldInput("status", "input", false), fieldInput("stepId", "input", false)]) => ({
  ...appOffer("journeyEnrollmentCounts", "journey", "count", "count atLeast", [fieldInput("journeyId", "record"), ...more], "query"),
  effect: "Count runs for this journey.",
});
test("MI6 coverage journey run counts read only the selected journey", async () => {
  const task = counts();
  const p = direct(journeyTarget(task), taskPage("Count"), () => ({ tasks: [journeyList, task] }), {
    journeyEnrollmentCounts: rows({ count: 12, atLeast: false }),
  });
  ok(await p.open(), "no read");
  same(p.last().step.id, "details", "no details");
  ok(shown(p.last()).includes("12"), "missing count");
  same(p.api.calls, [render("query", "journeyEnrollmentCounts", { journeyId: "welcome" })], "only the journey");
});
for (const [what, more] of [
  ["a required filter", [fieldInput("status", "input", true), fieldInput("stepId", "input", false)]],
  ["a fixed filter", [fieldInput("status", "fixed", false, { value: "failed" })]],
  ["an unknown filter", [fieldInput("email", "input", false)]],
] as const)
  test("MI6 coverage journey run counts with " + what + " stay a preview", async () => {
    const task = counts([...more]);
    const p = direct(journeyTarget(task), taskPage("Count"), () => ({ tasks: [journeyList, task] }));
    ok(!(await p.open()), "unreviewed read handled");
    same(p.api.calls.length, 0, "call");
  });

// Through the page: the review, the write, the return and the history.
// A revocation returns to the list, which keeps the result after it loads.
test("MI6 coverage a pause returns to the machine and a revocation to the list, and Back skips the change", async () => {
  const change = machineChange("fleetPause", "pause", [pausedInput(true)]);
  const revoke = machineChange("fleetRevoke", "revoke");
  const writes: unknown[] = [];
  let lists = 0;
  const p = navigatorAt({
    myApps: catalogue([fleetApp]),
    interfaceAppForMe: (args) => described(fleetApp, args.recordId ? [machineList, change, revoke] : [machineList]),
    fleetMachines: () => {
      lists++;
      return rows({ machines: [{ agent: { ID: "mine" }, name: "Lab", owner: "hidden" }] });
    },
    fleetPause: (args) => {
      writes.push(args);
      return rows({ ok: true });
    },
    fleetRevoke: (args) => {
      writes.push(args);
      return rows({ ok: true });
    },
  });
  try {
    await p.press("Fleet");
    await p.press("Machine");
    await p.press("List machines");
    await p.press("Lab");
    await p.press("Changes with consequences");
    await p.press("Pause");
    await p.at("review");
    same(writes.length, 0, "write before confirmation");
    await p.press("Confirm");
    await p.at("record");
    same(writes, [{ id: "mine", paused: true }], "unexpected operands");
    ok(p.host.textContent!.includes("Lab paused."), "missing result");
    history.back();
    await p.at("records");
    await p.press("Lab");
    await p.press("Changes with consequences");
    await p.press("Revoke");
    await p.at("review");
    const before = lists;
    await p.press("Confirm");
    await p.at("records");
    await until("list loaded", () => lists > before && !!p.host.querySelector('[data-role="collection"]'));
    await new Promise((resolve) => setTimeout(resolve, 50));
    same(writes.at(-1), { id: "mine" }, "unexpected revocation operands");
    ok(p.host.textContent!.includes("Lab revoked."), "result lost when the list loaded");
    history.back();
    await p.at("actions");
  } finally {
    await p.stop();
  }
});
test("MI6 coverage the pairing code is never restored by Back, Forward or a return", async () => {
  let calls = 0;
  const p = navigatorAt({
    myApps: catalogue([fleetApp]),
    interfaceAppForMe: () => described(fleetApp, [machineList], [pairing]),
    fleetPairCode: () => {
      calls++;
      return rows({ code: "ABCD2345" });
    },
  });
  try {
    await p.press("Fleet");
    await p.press("Protected workflows");
    await p.press(pairing.title);
    await p.at("pair");
    await p.press("Get a code");
    await p.at("code");
    ok(p.host.textContent!.includes("ABCD2345"), "missing code");
    history.back();
    await p.at("workflows");
    ok(!p.host.textContent!.includes("ABCD2345"), "code kept on screen");
    history.forward();
    await p.at("pair");
    ok(!p.host.textContent!.includes("ABCD2345"), "code restored from history");
    same(calls, 1, "request on return");
    await p.press("Get a code");
    await p.at("code");
    await p.press("Done");
    await p.at("workflows");
    ok(!p.host.textContent!.includes("ABCD2345"), "code kept after Done");
    same(calls, 2, "requests");
  } finally {
    await p.stop();
  }
});

test("MI6 coverage a pairing code is never drawn after the person leaves", async () => {
  let here = true,
    checks = 0;
  const p = direct(
    pairTarget,
    workflowPage,
    () => ({ tasks: [machineList], workflows: [pairing] }),
    { fleetPairCode: rows({ code: "ABCD2345" }) },
    {
      live: () => here,
      // The second check follows the code's request. The person has left by then.
      authorized: async () => {
        if (++checks === 2) here = false;
        return true;
      },
    },
  );
  ok(await p.open(), "no pairing step");
  const before = p.count();
  p.last().act("code", {});
  await until("code requested", () => p.api.calls.length === 1 && checks === 2);
  await new Promise((resolve) => setTimeout(resolve, 20));
  same(p.count(), before, "drawn after the person left");
});
test("MI6 coverage a pairing code is drawn as a code with the characters it uses", async () => {
  const p = direct(pairTarget, workflowPage, () => ({ tasks: [machineList], workflows: [pairing] }), {
    fleetPairCode: rows({ code: "ABCD2345" }),
  });
  ok(await p.open(), "no pairing step");
  p.last().act("code", {});
  await until("code", () => p.last().step.id === "code");
  const [fact] = p.last().step.facts ?? [];
  same(fact?.format, "code", "not drawn as a code");
  ok(!!fact?.note?.includes("2 to 7"), "no note on the characters");
});
for (const [what, offline, answer, heading, says, sent] of [
  ["offline", true, rows({ code: "ABCD2345" }), "No code was issued", "offline", 0],
  ["after a lost reply", false, { kind: "unreachable" } as ApiOutcome, "The code did not arrive", "may have been issued", 1],
] as const)
  test("MI6 coverage pairing " + what + " says whether a code may exist and offers another", async () => {
    let lost: boolean = offline;
    const p = direct(
      pairTarget,
      workflowPage,
      () => ({ tasks: [machineList], workflows: [pairing] }),
      { fleetPairCode: answer },
      { offline: () => lost },
    );
    ok(await p.open(), "no pairing step");
    p.last().act("code", {});
    await until(what, () => p.last().step.id === "problem");
    same(p.last().step.title, heading, "heading");
    ok(String(p.last().step.lead).includes(says), "lead");
    same(p.api.calls.length, sent, "requests");
    ok(!!p.last().step.actions?.some((a) => a.id === "code"), "no way to get another code");
    lost = false;
    p.last().act("code", {});
    await until("another request", () => p.api.calls.length === sent + 1);
  });
test("MI6 coverage a change that cannot be sent says no change was made", async () => {
  const change = machineChange("fleetRevoke", "revoke");
  const p = direct(machineAt(change), taskPage("Revoke"), () => ({ tasks: [machineList, change] }), {}, { offline: () => true });
  ok(await p.open(), "no reviewed step");
  p.last().act("confirm", {});
  await until("problem", () => p.last().step.id === "problem");
  same(p.last().step.title, "No change was made", "heading");
  same(p.api.calls.length, 0, "sent while offline");
});
test("MI6 coverage a lost reply after Confirm asks the person to check the result", async () => {
  const change = machineChange("fleetRevoke", "revoke");
  const p = direct(machineAt(change), taskPage("Revoke"), () => ({ tasks: [machineList, change] }), {
    fleetRevoke: { kind: "unreachable" },
  });
  ok(await p.open(), "no reviewed step");
  p.last().act("confirm", {});
  await until("problem", () => p.last().step.id === "problem");
  same(p.last().step.title, "Check the current result", "heading");
  same(p.api.calls.length, 1, "requests");
  ok(!p.exited(), "an unconfirmed change was reported");
});
for (const [what, reply] of [
  ["a receipt that saved nothing", { journeyId: "v1:campaigns:journey:welcome", status: "paused", saved: false, revision: journeyAt }],
  ["a receipt for another journey", { journeyId: "v1:campaigns:journey:other", status: "paused", saved: true, revision: journeyAt }],
  ["a receipt without a revision", { journeyId: "v1:campaigns:journey:welcome", status: "paused", saved: true }],
] as const)
  test("MI6 coverage a journey change with " + what + " is not reported done", async () => {
    const change = journeyChange("pause");
    const p = direct(journeyTarget(change), taskPage("pause"), () => ({ tasks: [journeyList, change] }), {
      campaignSetJourneyState: rows(reply),
    });
    ok(await p.open(), "no reviewed step");
    p.last().act("confirm", {});
    await until("result", () => !!p.exited() || p.last().step.id === "problem");
    ok(!p.exited(), "reported done");
    same(p.last().step.title, "Check the current result", "heading");
  });

// A protected workflow's text names only what exists: a page of this
// interface or an os-deploy command. Otherwise it says plainly that this
// interface cannot do it yet.
const handoffCases: [string, string[]][] = [
  ["identity.sessions", ["cannot end your other sessions yet", "Sign out ends this one"]],
  ["identity.passkeys", ["enrolment link from an administrator", "cannot rename or remove a passkey yet"]],
  ["identity.badges", ["cannot issue or revoke a badge yet"]],
  ["identity.personalTokens", ["cannot issue or revoke personal tokens yet"]],
  ["identity.activity", ["cannot show your sign-in activity yet"]],
  ["identity.avatar", ["cannot upload a profile photo yet"]],
  ["identity.privacy", ["cannot request a data export or schedule account deletion yet"]],
  ["identity.admission", ["cannot review access requests yet"]],
  ["identity.invitations", ["cannot review invitations to join yet", "pending owner invitations under Ownership"]],
  ["identity.directory", ["cannot review or change people's details yet"]],
  ["identity.audit", ["cannot show the security audit log yet"]],
  ["identity.revocation", ["cannot review or revoke another person's sessions or tokens yet"]],
  ["identity.groups", ["cannot review or change group membership yet"]],
  ["identity.accounts", ["cannot create, change or archive accounts yet"]],
  ["identity.configuration", ["cannot review or change instance settings or client registrations yet"]],
  ["identity.machines", ["cannot review, issue or revoke node tokens yet", "To disconnect a Fleet machine, use Fleet"]],
  ["branding.createKit", ["cannot create a brand kit yet"]],
  ["branding.editKit", ["cannot edit a brand kit or its palette yet"]],
  ["branding.assets", ["cannot upload or remove brand assets yet"]],
  ["branding.downloads", ["cannot download the files yet"]],
  ["pipelines.credentials", ["os-deploy credential ", "os-deploy credential-revoke", "Keep that ID"]],
  ["campaigns.retry", ["os-deploy email-retry", "os-deploy email-status"]],
  ["campaigns.journeyEditor", ["os-deploy email-apply"]],
  ["campaigns.enrollments", ["cannot list a journey's individual runs yet", "os-deploy email-status"]],
  ["campaigns.newsletter", ["os-deploy newsletter", "os-deploy email-links"]],
  ["campaigns.templateHistory", ["only a template's current revision", "cannot show an earlier one yet"]],
  ["deployables.registration", ["Repositories"]],
  ["deployables.domainGuidance", ["Domains and verification", "awaits DNS or verification", "os-deploy domain "]],
  ["deployables.storeSetup", ["os-deploy store", "os-deploy sandbox-store"]],
  ["deployables.storeOverrides", ["cannot change per-store settings yet", "use Application settings"]],
  ["fleet.share", ["cannot choose who may use this machine yet"]],
  ["email.connection", ["os-deploy email-connection", "os-deploy email-feedback ", "os-deploy email-feedback-clear"]],
];
for (const [id, says] of handoffCases)
  test("MI6 coverage the " + id + " workflow says only what exists", async () => {
    const page: Page = { step: "workflow", title: "Private action", path: "Home / Apps" };
    const p = direct({ app: id.split(".")[0]!, task: id }, page, () => ({
      tasks: [],
      workflows: [{ id, title: "Private action" }],
    }));
    await p.open();
    for (const s of says) ok(!!page.lead?.includes(s), id + " does not say: " + s);
    ok(!/handler|ceremony|administration|editor\b/i.test(page.lead ?? ""), id + " names something that does not exist");
    same(p.api.calls.length, 0, "a workflow text made a call");
  });
