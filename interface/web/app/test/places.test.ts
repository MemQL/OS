// An app is organised by its kinds of object and its own pages. Its screen
// lists them, each kind's screen opens on its list with its other tasks
// below, and each page shows its tasks and workflows. Each task and
// workflow sits behind one of them, at an address of its own.
import { test, ok, same } from "./harness";
import { fakeApi, rows } from "./fakes";
import { allowance } from "./allowance";
import { navigatorAt, catalogue, described, summary, listTask, audienceList, until, appOffer, fieldInput, stamp } from "./signedin.test";
import { describe, destination } from "../src/flow/actions";
import { addressOf } from "../src/flow/address";
import { checks, type Target } from "../src/flow/destinations";

const here = () => location.pathname + location.search;
const refusal = { kind: "refused", code: "PermissionDenied", reference: "" } as const;
const campaigns = summary("campaigns", "Campaigns");
const identity = summary("identity", "Identity");

// A task no reviewed adapter or form handles: a preview of what it does.
const plain = (id: string, subject: string, intent: string, effect: string) => ({
  id,
  operation: id.split(".")[0]!,
  channel: "adapter",
  subject,
  intent,
  effect,
  confirm: true,
  inputs: [],
});
const senderList = {
  ...listTask,
  id: "senderIdentitiesForAccount.list",
  operation: "senderIdentitiesForAccount",
  subject: "sender",
  effect: "List sender identities.",
};
const journeyList = { ...listTask, id: "journeys.list", operation: "journeys", subject: "journey", effect: "List journeys." };
const create = plain("change.create", "template", "create", "Start a template.");
const readiness = plain("campaignSendingReadiness.check", "delivery", "check", "Check whether this organization can send mail.");
const pause = plain("deliveryPause.pause", "delivery", "pause", "Stop sending for now.");
const linkKeys = { id: "campaigns.linkKeys", title: "Manage email link keys" };
const journeyEditor = { id: "campaigns.journeyEditor", title: "Edit automation triggers and steps" };

// Campaigns' kinds and pages as its declarations hold them. An answer
// carries those it offers a task or workflow of, each naming only those.
const kinds = [
  { id: "audience", name: "audience", plural: "audiences", list: "audiences.list", title: "name" },
  { id: "template", name: "template", plural: "templates", list: "templatesForAccount.list", create: ["change.create"], title: "name" },
  { id: "sender", name: "sender", plural: "senders", list: "senderIdentitiesForAccount.list", title: "fromName" },
  { id: "journey", name: "journey", plural: "journeys", list: "journeys.list", title: "name" },
];
const pages = [
  { id: "delivery", name: "Delivery", tasks: [readiness.id, pause.id] },
  { id: "linkKeys", name: "Email link keys", workflows: [linkKeys.id] },
  { id: "journeyEditor", name: "Automation triggers and steps", workflows: [journeyEditor.id] },
];
type Offered = { id: string };
function answer(tasks: Offered[], workflows: Offered[] = []) {
  const ids = new Set([...tasks, ...workflows].map((x) => x.id));
  const some = (names?: string[]) => names?.filter((n) => ids.has(n));
  const offeredKinds = kinds
    .map((k) => ({ ...k, list: ids.has(k.list) ? k.list : undefined, create: some(k.create) }))
    .filter((k) => k.list || k.create?.length);
  const offeredPages = pages
    .map((p) => ({ ...p, tasks: some(p.tasks), workflows: some(p.workflows) }))
    .filter((p) => p.tasks?.length || p.workflows?.length);
  return described({ ...campaigns, kinds: offeredKinds, pages: offeredPages }, tasks, workflows);
}
const owner = { tasks: [listTask, create, audienceList, senderList, journeyList, readiness, pause], workflows: [linkKeys, journeyEditor] };
const viewer = { tasks: [listTask, audienceList], workflows: [] };
const letters = ["a1", "a2", "a3"].map((id) => ({ id: "v1:campaigns:template:" + id, name: "Letter " + id, status: "draft" }));

/** Campaigns as the person sees it: everything for the owner, two lists for the viewer. */
function campaignsAt(person: { tasks: Offered[]; workflows: Offered[] }, at?: string) {
  return navigatorAt(
    {
      myApps: catalogue([campaigns]),
      interfaceAppForMe: (args) => (args.app === "campaigns" ? answer(person.tasks, person.workflows) : refusal),
      templatesForAccount: rows(...letters),
      audiences: rows({ id: "chosen", name: "Summer", status: "active" }),
      senderIdentitiesForAccount: rows({ id: "desk", fromName: "News desk", status: "active" }),
      journeys: rows({ id: "welcome", name: "Welcome", status: "draft" }),
    },
    undefined,
    at,
  );
}

/** The labels of the items listed, in order. */
const listed = (host: HTMLElement) =>
  [...host.querySelectorAll("li[data-item] .mi-item-label")].map((label) => label.textContent ?? "");
/** The label and the words of the item's control, of each item listed. */
const controls = (host: HTMLElement) =>
  [...host.querySelectorAll("li[data-item] button")].map((b) => b.getAttribute("aria-label") ?? "");

// The screens below change history 72 times in all. They wait only when
// the browser would not allow that many now.
test("MI7 kinds and pages wait until the browser allows their history changes", () => allowance(72));

test("MI7 an app's screen lists its kinds by their plural and its pages by their names, as offered", async () => {
  for (const [who, person, expected] of [
    [
      "owner",
      owner,
      ["Audiences", "Templates", "Senders", "Journeys", "Delivery", "Email link keys", "Automation triggers and steps"],
    ],
    ["viewer", viewer, ["Audiences", "Templates"]],
  ] as const) {
    const p = campaignsAt(person);
    try {
      await p.press("Campaigns");
      await p.at("app");
      same(listed(p.host), expected, who + "'s kinds and pages");
      ok(!p.find("Protected workflows"), who + ": a workflow listed again beside its page");
      ok(!p.find("List templates") && !p.find("Template"), who + ": a task or a subject group on the app's screen");
    } finally {
      await p.stop();
    }
  }
});

test("MI7 Identity lists its pages, and Ownership once", async () => {
  const owned = {
    ...identity,
    ownerRevision: "position",
    ownerRoles: [
      { subject: "instance", label: "Instance Owner" },
      { subject: "organization", label: "Organization Owner" },
    ],
  };
  const profile = { ...appOffer("currentUser", "profile", "read", "displayName"), effect: "Review your profile." };
  const accounts = { ...appOffer("accounts", "account", "list", "accounts sessionAccountId", [], "session"), effect: "List your accounts and the current selection." };
  const switching = {
    ...appOffer("accountSwitch", "account", "switch", "accountId setBy", [fieldInput("accountId", "previous")], "session"),
    id: "accounts.switch",
  };
  // An owner's offer: Identity's own, drawn only on the owner settings screen.
  const transfer = {
    id: "ownership.instance.transfer",
    intent: "transfer",
    subject: "instance",
    channel: "identity",
    operation: "ownership",
    adapter: "ownerSettings",
    label: "Transfer the Instance Owner",
    effect: "Hand the instance to another owner.",
    shape: "one",
    outputs: ["instance", "organization"],
    confirm: true,
    inputs: [{ name: "email", required: true, type: "email", source: "input", maxLength: 254 }],
  };
  const tasks = [profile, { ...accounts, id: "accounts.list" }, switching, transfer];
  const p = navigatorAt(
    {
      myApps: catalogue([owned]),
      interfaceAppForMe: described(
        {
          ...owned,
          pages: [
            { id: "profile", name: "Profile", tasks: [profile.id] },
            { id: "myAccounts", name: "Your accounts", tasks: ["accounts.list", "accounts.switch"] },
            { id: "ownership", name: "Ownership", tasks: [transfer.id] },
          ],
        },
        tasks,
      ),
    },
    async (body) => (body.action === "settings" ? { revision: "position", instance: true, instanceName: "Operator" } : undefined),
  );
  try {
    await p.press("Identity");
    await p.at("app");
    same(listed(p.host), ["Ownership", "Profile", "Your accounts"], "Identity's pages");
    await p.press("Your accounts");
    await p.at("actions");
    same(here(), "/apps/identity/myAccounts?account=self", "the page's address");
    same(listed(p.host), ["List your accounts and the current selection", "Switch"], "the page's tasks");
    await p.press("Back");
    await p.press("Ownership");
    await p.at("ownership");
    same(here(), "/apps/identity/~ownership?account=self", "owner settings");
    ok(p.find("Transfer the Instance Owner"), "the owner's offer on its own screen");
  } finally {
    await p.stop();
  }
});

test("MI7 a kind's screen opens on its list, with the kind's other tasks below it", async () => {
  const p = campaignsAt(owner);
  try {
    await p.press("Campaigns");
    await p.press("Templates");
    await p.at("records");
    same(here(), "/apps/campaigns/template?account=self", "the kind's address");
    same(p.host.querySelector('[data-role="title"]')?.textContent, "Templates", "the list's title: the kind's plural");
    same(listed(p.host), ["Letter a1", "Letter a2", "Letter a3", "Create"], "the list, then the kind's create");
    same(controls(p.host).at(-1), "Details: Create", "the create, drawn as a menu draws it");
    ok(p.host.textContent?.includes("Start a template."), "the create's effect");
    ok(!p.find("List templates"), "the list offered again below itself");
    ok(p.api.calls.includes('query templatesForAccount(accountId: "self")'), "the list read in the session's account");
    await p.press("Create");
    await p.at("task");
    same(here(), "/apps/campaigns/template/change.create?account=self", "the create's address");
    await p.press("Back");
    await p.at("records");
    await p.press("Letter a2");
    await p.at("record");
    same(here(), "/apps/campaigns/template/a2?account=self", "a record's address");
    await p.press("Back");
    await p.at("records");
    // Each other kind's screen is its list too, read through the list's own
    // operation: the stand-in's rows, and nothing else.
    for (const [kind, label, operation, shown] of [
      ["audience", "Audiences", "audiences", ["Summer"]],
      ["sender", "Senders", "senderIdentitiesForAccount", ["News desk"]],
      ["journey", "Journeys", "journeys", ["Welcome"]],
    ] as const) {
      await p.press("Back");
      await p.press(label);
      await p.at("records");
      same(here(), "/apps/campaigns/" + kind + "?account=self", label + ": the kind's address");
      await until(label + ": its rows", () => listed(p.host).length > 0);
      same(listed(p.host), shown, label + ": its stand-in rows, and nothing else");
      same(p.host.querySelector('[data-role="title"]')?.textContent, label, label + ": its title, the kind's plural");
      ok(p.api.calls.some((c) => c.startsWith("query " + operation + "(")), label + ": its list was not read");
    }
  } finally {
    await p.stop();
  }
});

test("MI7 a kind's screen keeps its tasks below the list when no record is listed or matches", async () => {
  const p = navigatorAt({
    myApps: catalogue([campaigns]),
    interfaceAppForMe: answer([listTask, create]),
    templatesForAccount: rows(),
  });
  try {
    await p.press("Campaigns");
    await p.press("Templates");
    await p.at("records");
    same(listed(p.host), ["Create"], "the create below an empty list");
    ok(p.host.textContent?.includes("Nothing available here."), "an empty list says so");
  } finally {
    await p.stop();
  }
});

test("MI7 a kind whose list the page cannot draw, or the person may not use, opens on its tasks", async () => {
  const notes = summary("notes", "Notes");
  const entries = plain("entries.list", "entry", "list", "List entries.");
  const write = plain("entryWrite.create", "entry", "create", "Write an entry.");
  const kind = { id: "entry", name: "entry", plural: "entries", list: entries.id, create: [write.id], title: "name" };
  for (const [who, tasks, expected] of [
    ["a list no reviewed adapter reads", [entries, write], ["List entries", "Create"]],
    ["no list offered", [write], ["Create"]],
  ] as const) {
    const ids = tasks.map((t) => t.id);
    const p = navigatorAt({
      myApps: catalogue([notes]),
      interfaceAppForMe: described(
        { ...notes, kinds: [{ ...kind, list: ids.includes(entries.id) ? kind.list : undefined }] },
        [...tasks],
      ),
    });
    try {
      await p.press("Notes");
      await p.press("Entries");
      await p.at("actions");
      same(here(), "/apps/notes/entry?account=self", who + ": the kind's address");
      same(listed(p.host), expected, who + ": the kind's tasks");
      ok(!p.api.calls.some((c) => c.includes("entries")), who + ": an unreviewed list was read");
    } finally {
      await p.stop();
    }
  }
});

test("MI7 a page shows its tasks and workflows, and each has an address", async () => {
  const p = campaignsAt(owner);
  try {
    await p.press("Campaigns");
    await p.press("Delivery");
    await p.at("actions");
    same(here(), "/apps/campaigns/delivery?account=self", "the page's address");
    same(p.host.querySelector('[data-role="title"]')?.textContent, "Delivery", "the page's name");
    same(listed(p.host), ["Check", "Changes with consequences"], "the page's tasks");
    await p.press("Check");
    await p.at("task");
    same(here(), "/apps/campaigns/delivery/campaignSendingReadiness.check?account=self", "a page's task");
    await p.press("Back");
    await p.press("Changes with consequences");
    await p.at("consequences");
    same(here(), "/apps/campaigns/delivery/~consequences?account=self", "the page's changes with consequences");
    same(listed(p.host), ["Pause"], "the page's change with consequences");
    await p.press("Back");
    await p.press("Back");
    await p.press("Email link keys");
    await p.at("actions");
    same(here(), "/apps/campaigns/linkKeys?account=self", "a page of a workflow");
    same(listed(p.host), ["Manage email link keys"], "the page's workflow");
    same(controls(p.host), ["Details: Manage email link keys"], "the workflow's control");
    ok(p.host.textContent?.includes("Protected"), "the workflow is marked as protected");
    await p.press("Manage email link keys");
    await p.at("workflow");
    same(here(), "/apps/campaigns/linkKeys/campaigns.linkKeys?account=self", "the workflow's address");
    same(p.host.querySelector('[data-role="title"]')?.textContent, "Manage email link keys", "the workflow's title");
    ok(p.host.textContent?.includes("os-deploy email-link-key"), "the workflow's own way, described and not run");
    ok(!p.api.calls.some((c) => /linkKeys|campaignSendingReadiness|deliveryPause/.test(c.split("(")[0]!)), "a task or workflow ran");
  } finally {
    await p.stop();
  }
});

// The app's screen, each of its kinds and pages, and their changes with
// consequences, as the answer gives them, with no page drawn: each task and
// workflow is behind one entry, at an address that names it.
test("MI7 one kind or page of an app leads to each of its tasks and workflows, and no other does", async () => {
  const a = await describe(checks, fakeApi({ interfaceAppForMe: answer(owner.tasks, owner.workflows) }), "campaigns", stamp);
  ok(a, "the answer");
  const reached: string[] = [];
  const last = (t: Target) => decodeURIComponent(addressOf(t, "self").split("?")[0]!.split("/").at(-1)!);
  const app = destination(a, { app: "campaigns" });
  same(app?.step, "app", "the app's screen");
  for (const entry of app!.choices!) {
    const screen = destination(a, entry.target);
    ok(screen, entry.label + ": no screen");
    ok(["records", "actions"].includes(screen.step), entry.label + ": the screen of a kind or page");
    if (screen.step === "records") {
      // A kind's screen is drawn from the list the kind names; the test of
      // each kind's screen above sees that list read and its rows drawn.
      const kind = kinds.find((k) => k.id === entry.target.place);
      const list = owner.tasks.find((t) => t.id === kind?.list);
      ok(list, entry.label + ": a list of no kind");
      same(entry.target.list, list.id, entry.label + ": the list its screen reads");
      reached.push(list.id);
    }
    for (const item of (screen.step === "records" ? screen.more : screen.choices) ?? []) {
      if (!item.target.sensitive) {
        reached.push(last(item.target));
        continue;
      }
      const careful = destination(a, item.target);
      same(careful?.step, "consequences", entry.label + ": its changes with consequences");
      for (const change of careful!.choices!) reached.push(last(change.target));
    }
  }
  same(
    [...reached].sort(),
    [...owner.tasks, ...owner.workflows].map((x) => x.id).sort(),
    "each task and workflow, reached once",
  );
});

test("MI7 a kind and a page come back from their addresses alone, and Back and Forward move between them", async () => {
  const app = "/apps/campaigns?account=self";
  const kind = "/apps/campaigns/template?account=self";
  const page = "/apps/campaigns/delivery?account=self";
  const shown = (host: HTMLElement) => [host.dataset.step, ...listed(host)].join(" | ");
  let p = campaignsAt(owner);
  const seen = new Map<string, string>();
  try {
    await p.press("Campaigns");
    await p.press("Templates");
    await p.at("records");
    await until("the list's rows", () => listed(p.host).includes("Letter a1"));
    seen.set(kind, shown(p.host));
    history.back();
    await p.at("app");
    same(here(), app, "Back from a kind");
    await p.press("Delivery");
    await p.at("actions");
    same(here(), page, "a page");
    seen.set(page, shown(p.host));
    history.back();
    await p.at("app");
    history.forward();
    await p.at("actions");
    same(here(), page, "Forward to a page");
    history.go(-2);
    await p.at("home");
    history.go(2);
    await p.at("actions");
    same(here(), page, "Forward twice");
  } finally {
    await p.stop();
  }
  for (const [address, screen] of seen) {
    // A reload, or the address opened in a new tab, has nothing but the address.
    p = campaignsAt(owner, address);
    try {
      await until("the screen at " + address, () => shown(p.host) === screen);
      same(here(), address, "the address opened anew");
      await p.press("Back");
      await p.at("app");
      same(here(), app, "up from " + address);
      await p.press("Back");
      await p.at("home");
      same(here(), "/", "Home");
    } finally {
      await p.stop();
    }
  }
});

test("MI7 an address naming nothing the person can open there, offered elsewhere or not at all, gets one answer", async () => {
  const answers: string[] = [];
  for (const address of [
    "/apps/campaigns/journey?account=self",
    "/apps/campaigns/delivery?account=self",
    "/apps/campaigns/linkKeys/campaigns.linkKeys?account=self",
    "/apps/campaigns/nosuch?account=self",
    "/apps/campaigns/template/templatesForAccount.list?account=self",
    "/apps/campaigns/template/change.create?account=self",
    "/apps/campaigns/~protected?account=self",
    "/apps/campaigns/template/~explain?account=self",
  ]) {
    const p = campaignsAt(viewer, address);
    try {
      await p.at("unavailable");
      same(here(), address, "the address it answers");
      answers.push(p.host.textContent ?? "");
    } finally {
      await p.stop();
    }
  }
  // The owner has these, but not at these addresses.
  for (const address of [
    "/apps/campaigns/template/templatesForAccount.list?account=self",
    "/apps/campaigns/~protected/campaigns.linkKeys?account=self",
    "/apps/campaigns/delivery/campaigns.linkKeys?account=self",
    "/apps/campaigns/delivery/~consequences/campaignSendingReadiness.check?account=self",
    "/apps/campaigns/linkKeys/~consequences?account=self",
  ]) {
    const p = campaignsAt(owner, address);
    try {
      await p.at("unavailable");
      answers.push(p.host.textContent ?? "");
    } finally {
      await p.stop();
    }
  }
  same([...new Set(answers)].length, 1, "one answer for every address of nothing the person can open");
  ok(answers[0]?.includes("This page is not available"), "the answer");
});

test("MI7 an answer whose kind and page share an identifier is refused", async () => {
  const p = navigatorAt({
    myApps: catalogue([campaigns]),
    interfaceAppForMe: described(
      { ...campaigns, kinds: [kinds[1]], pages: [{ id: "template", name: "Template help", tasks: [readiness.id] }] },
      [listTask, readiness],
    ),
    templatesForAccount: rows(...letters),
  });
  try {
    await p.press("Campaigns");
    await p.at("problem");
    ok(!p.find("Templates") && !p.find("Template help"), "a kind or page of the refused answer");
  } finally {
    await p.stop();
  }
});
