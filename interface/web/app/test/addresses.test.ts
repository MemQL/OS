// Every workspace screen has an address of its own. A reload, Back and
// Forward, a new tab and signing in again land on that screen, checked anew
// against the person's access and account. An address names identifiers
// only: never typed text, a record's name, a token or an email address, and
// no history entry holds one either.
import { test, ok, same } from "./harness";
import { SESSION, fakeApi, rows, type ApiAnswer } from "./fakes";
import { primaries, role } from "./fixtures";
import { allowance } from "./allowance";
import { button, servedJSON } from "./welcome.stage";
import type { Result, Session } from "../src/ports";
import type { WelcomePort } from "../src/firstvisit";
import * as welcome from "../src/welcome/main";
import {
  navigatorAt,
  pageAt,
  catalogue,
  campaigns,
  described,
  listTask,
  until,
  stamp,
  summary,
  formSite,
  audienceList,
  audienceTask,
  fieldInput,
  appOffer,
  declared,
  NO_SESSION,
  USER,
} from "./signedin.test";

const here = () => location.pathname + location.search;
const other = "b".repeat(64);
const refusal = { kind: "refused", code: "PermissionDenied", reference: "" } as const;
const identity = summary("identity", "Identity");
const switching = {
  ...appOffer("accountSwitch", "account", "switch", "accountId setBy", [fieldInput("accountId", "previous")], "session"),
  id: "accounts.switch",
};
const change = (intent: string) => ({
  id: "change." + intent,
  operation: "change",
  channel: "adapter",
  subject: "template",
  intent,
  effect: "Choose " + intent + ".",
  confirm: true,
  inputs: [],
});
const letters = ["a1", "a2", "a3"].map((id) => ({ id: "v1:campaigns:template:" + id, name: "Letter " + id, status: "draft" }));
const links = { id: "campaigns.links", title: "Private links" };
const share = { id: "campaigns.share", title: "Share this template" };
// Campaigns' templates, drawn from their list, with a create and a change
// with consequences, and a page of its own for the private links.
const declaredCampaigns = {
  ...campaigns,
  kinds: [
    { id: "template", name: "template", plural: "templates", list: listTask.id, create: ["change.create"], facts: ["change.discard"] },
  ],
  pages: [{ id: "links", name: "Links", workflows: [links.id] }],
};
const names: Record<string, string> = { self: "Example Organization", second: "Second Organization" };

/**
 * What the API knows: the session's account, the access scope, whether
 * Campaigns is granted, the person's accounts, and whether a page of
 * Identity holds the account switch.
 */
interface World {
  session: string;
  scope: string;
  allowed: boolean;
  members: string[];
  switchable: boolean;
}
const world = (): World => ({ session: "self", scope: stamp, allowed: true, members: ["self", "second"], switchable: true });

/**
 * Campaigns with a list of templates, an action and a change with
 * consequences on the kind and on each template, a page of a protected
 * workflow, and a template's own protected workflow; Identity with the
 * account switch on its page. The page starts at the address given, or on
 * Home, with the welcome's loads when given.
 */
function campaignsAt(w: World, at?: string, refreshes?: Result<Session>[], loads?: WelcomePort) {
  return navigatorAt(
    {
      myApps: () => catalogue([campaigns, identity], w.scope),
      myAccounts: () =>
        rows({
          accounts: w.members.map((accountId) => ({ accountId, name: names[accountId] ?? accountId, role: "owner" })),
          sessionAccountId: w.session,
        }),
      interfaceAppForMe: (args) => {
        if (!w.allowed || args.recordId === "locked" || (args.app !== "campaigns" && args.app !== "identity"))
          return refusal;
        if (args.app === "identity")
          return described(w.switchable ? identity : { ...identity, pages: [] }, [switching], [], w.scope);
        return letters.some((l) => l.id.endsWith(":" + args.recordId))
          ? described(
              declaredCampaigns,
              [listTask, change("create"), change("discard"), change("publish"), change("archive")],
              [links, share],
              w.scope,
            )
          : described(declaredCampaigns, [listTask, change("create"), change("discard")], [links], w.scope);
      },
      templatesForAccount: rows(...letters),
      accountSwitch: (args) => {
        w.session = String(args.accountId);
        w.scope = w.scope === stamp ? other : stamp;
        return rows({ accountId: args.accountId, setBy: "chosen" });
      },
    },
    undefined,
    at,
    refreshes,
    loads,
  );
}

/** Presses the button a person sees with these words, once it is there and enabled. */
async function tap(host: HTMLElement, words: string) {
  await until(words, () => !!button(host, words) && !button(host, words)!.disabled);
  button(host, words)!.click();
}

/** The welcome's loads, as the page has them, in a browser that has kept no entry of it. */
const welcomeLoads = (): WelcomePort => ({
  keep: { read: () => null, write: () => {}, mark: () => {} },
  module: () => Promise.resolve(welcome),
  styles: () => Promise.resolve(),
  document: () => servedJSON(),
  seed: () => 7,
  reducedMotion: () => true,
});

// The walks below change history about 150 times in all: they start in a
// window of the browser's own. Waiting for one can take ten seconds, longer
// than a test may last, so two tests wait.
for (const turn of ["", ", still"])
  test("MI7 addresses wait until the browser allows their history changes" + turn, () => allowance(199));

/** What a screen shows, apart from a record's name: its step and its controls. */
const screen = (host: HTMLElement) =>
  [host.dataset.step, ...[...host.querySelectorAll("button")].map((b) => b.getAttribute("aria-label") ?? b.textContent)].join(
    " | ",
  );

test("MI7 every Campaigns screen has its own address, a reload lands on it and Back leads up", async () => {
  const w = world();
  const seen: [string, string][] = [];
  let p = campaignsAt(w);
  const keep = async (step: string, address: string) => {
    await p.at(step);
    same(here(), address, step + " address");
    seen.push([address, screen(p.host)]);
  };
  try {
    await p.press("Campaigns");
    await keep("app", "/apps/campaigns?account=self");
    ok(!p.find("Protected workflows"), "a workflow on a page listed again");
    await p.press("Links");
    await keep("actions", "/apps/campaigns/links?account=self");
    await p.press("Private links");
    await keep("workflow", "/apps/campaigns/links/campaigns.links?account=self");
    await p.press("Back");
    await p.at("actions");
    await p.press("Back");
    await p.at("app");
    await p.press("Templates");
    await keep("records", "/apps/campaigns/template?account=self");
    ok(p.find("Letter a3") && p.find("Create"), "the kind's list and its create below it");
    await p.press("Create");
    await keep("task", "/apps/campaigns/template/change.create?account=self");
    await p.press("Back");
    await p.press("Changes with consequences");
    await keep("consequences", "/apps/campaigns/template/~consequences?account=self");
    await p.press("Discard");
    await keep("task", "/apps/campaigns/template/~consequences/change.discard?account=self");
    await p.press("Back");
    await p.at("consequences");
    await p.press("Back");
    await p.at("records");
    await p.press("Letter a1");
    await keep("record", "/apps/campaigns/template/a1?account=self");
    await p.press("Publish");
    await keep("task", "/apps/campaigns/template/a1/change.publish?account=self");
    await p.press("Back");
    await p.press("Changes with consequences");
    await keep("consequences", "/apps/campaigns/template/a1/~consequences?account=self");
    await p.press("Archive");
    await keep("task", "/apps/campaigns/template/a1/~consequences/change.archive?account=self");
    await p.press("Back");
    await p.at("consequences");
    await p.press("Back");
    await p.press("Protected workflows");
    await keep("workflows", "/apps/campaigns/template/a1/~protected?account=self");
    await p.press("Share this template");
    await keep("workflow", "/apps/campaigns/template/a1/~protected/campaigns.share?account=self");
  } finally {
    await p.stop();
  }
  // A reload keeps nothing but the address.
  for (const [address, shown] of seen) {
    p = campaignsAt(w, address);
    try {
      await until("the screen at " + address, () => screen(p.host) === shown);
      same(here(), address, "the address after a reload");
    } finally {
      await p.stop();
    }
  }
  // On a screen opened straight from its address, Back leads to the screen above it.
  p = campaignsAt(w, "/apps/campaigns/template/a1/~consequences/change.archive?account=self");
  try {
    await p.at("task");
    for (const [step, address] of [
      ["consequences", "/apps/campaigns/template/a1/~consequences?account=self"],
      ["record", "/apps/campaigns/template/a1?account=self"],
      ["records", "/apps/campaigns/template?account=self"],
      ["app", "/apps/campaigns?account=self"],
      ["home", "/"],
    ] as const) {
      await p.press("Back");
      await p.at(step);
      same(here(), address, "up to " + step);
    }
  } finally {
    await p.stop();
  }
});

// Fleet settings read through a reviewed adapter, as directory details.
const settingsRead = { ...appOffer("fleetSettings", "fleet settings", "read", "settings", [], "adapter"), adapter: "fleet.settings" };
const fleet = summary("fleet", "Fleet");
// Fleet's settings are on a page of their own.
const fleetSettings = { ...fleet, pages: [{ id: "settings", name: "Fleet settings", tasks: [settingsRead.id] }] };

test("MI7 measurement, owner settings and a read projection survive a reload", async () => {
  const owned = {
    ...identity,
    ownerRevision: "position",
    ownerRoles: [
      { subject: "instance", label: "Instance Owner" },
      { subject: "organization", label: "Organization Owner" },
    ],
  };
  const answers: Record<string, ApiAnswer> = {
    myApps: catalogue([owned, fleet]),
    interfaceAppForMe: (args) =>
      args.app === "fleet" ? described(fleetSettings, [settingsRead]) : described(owned, [ownerTask("transfer", "instance", true)]),
    fleetSettings: rows({ settings: { models: { small: ["model-a"] } } }),
  };
  const owner = async (body: Record<string, unknown>) =>
    body.action === "settings" ? { revision: "position", instance: true, instanceName: "Operator" } : undefined;
  const seen: [string, string][] = [];
  let p = navigatorAt(answers, owner);
  try {
    await p.press("Usage measurement");
    await p.at("measurement");
    same(here(), "/apps/interface/~measurement?account=self", "measurement");
    seen.push([here(), screen(p.host)]);
    await p.press("Back");
    await p.press("Identity");
    await p.press("Ownership");
    await p.at("ownership");
    same(here(), "/apps/identity/~ownership?account=self", "owner settings");
    seen.push([here(), screen(p.host)]);
    await p.press("Back");
    await p.at("app");
    await p.press("Back");
    await p.press("Fleet");
    await p.press("Fleet settings");
    await p.press("View fleet settings");
    await p.at("details");
    same(here(), "/apps/fleet/settings/fleetSettings.read?account=self", "a read projection");
    seen.push([here(), screen(p.host)]);
  } finally {
    await p.stop();
  }
  for (const [address, shown] of seen) {
    p = navigatorAt(answers, owner, address);
    try {
      await until("the screen at " + address, () => screen(p.host) === shown);
      same(here(), address, "the address after a reload");
    } finally {
      await p.stop();
    }
  }
});

// The guide's offers: a layout to compare on the app's page, and fields to
// explain on the audience list.
const audienceRows = { ...audienceList, outputs: ["id", "name", "status", "confirmation"] };
function guided(at?: string) {
  const revision = "e".repeat(64);
  return navigatorAt(
    {
      myApps: catalogue([campaigns]),
      interfaceAppForMe: () =>
        rows({
          version: 1,
          scope: stamp,
          revision: stamp,
          app: {
            ...campaigns,
            ...declared(campaigns, [listTask, audienceRows, audienceTask("new")]),
            workflows: [],
            tasks: [listTask, audienceRows, audienceTask("new")],
          },
          guide: { revision: stamp, documented: false, goals: ["explore"], candidates: { explore: ["template", "audience"] } },
          views: [
            { task: "audiences.list", kind: "table", revision },
            { task: "campaignSaveAudience.create", kind: "form", revision },
          ],
        }),
      audiences: rows({ id: "chosen", name: "Summer", status: "active", confirmation: "required" }),
    },
    undefined,
    at,
  );
}

test("MI7 comparing layouts and explaining fields survive a reload", async () => {
  const seen: [string, string][] = [];
  let p = guided();
  try {
    await p.press("Campaigns");
    await p.press("Compare layouts");
    await p.at("comparison");
    same(here(), "/apps/campaigns/~compare?account=self", "compare");
    seen.push([here(), screen(p.host)]);
    await p.press("Back");
    await p.at("app");
    await p.press("Audiences");
    await p.at("records");
    await p.press("Explain fields");
    await p.at("fields");
    same(here(), "/apps/campaigns/audience/~explain?account=self", "explain");
    seen.push([here(), screen(p.host)]);
  } finally {
    await p.stop();
  }
  for (const [address, shown] of seen) {
    p = guided(address);
    try {
      await until("the screen at " + address, () => screen(p.host) === shown);
      same(here(), address, "the address after a reload");
    } finally {
      await p.stop();
    }
  }
});

// A template's own read, which only the template a1 offers.
const templateRead = {
  id: "templateById.read",
  subject: "template",
  intent: "read",
  channel: "query",
  operation: "templateById",
  shape: "one",
  effect: "Show the template.",
  outputs: ["id", "name", "status"],
  inputs: [{ name: "templateId", source: "record", type: "string", required: true }],
};
// Notes on the audience list's status, as Fleet would suggest them.
const statusNotes = {
  kind: "table",
  component: "notes",
  fields: [
    {
      field: "status",
      label: "Status",
      explanation: "Whether new journeys can use it.",
      values: [{ value: "active", meaning: "Available for new journeys" }],
    },
  ],
};

/**
 * Campaigns with fields to explain: the audience list's, and those of a
 * template's own read, which only a1 has. zz9 is no template, and locked
 * one the person may not open; for both, as for any record, the offer is
 * the app's without the record's own tasks. Fleet suggests notes for the
 * list; with moved, the offer changes while it answers.
 */
function explaining(at: string, moved = false) {
  let revision = "e".repeat(64);
  return navigatorAt(
    {
      myApps: catalogue([campaigns]),
      interfaceAppForMe: (args) => {
        if (args.recordId === "locked") return refusal;
        const own = args.recordId === "a1" ? [templateRead] : [];
        return rows({
          version: 1,
          scope: stamp,
          revision: stamp,
          app: { ...campaigns, ...declared(campaigns, [listTask, audienceRows]), workflows: [], tasks: [listTask, audienceRows, ...own] },
          views: [
            { task: "audiences.list", kind: "table", revision },
            ...own.map((t) => ({ task: t.id, kind: "record", revision })),
          ],
        });
      },
      templatesForAccount: rows(...letters),
      audiences: rows({ id: "chosen", name: "Summer", status: "active", confirmation: "required" }),
      interfaceGuide: (args) => {
        if (args.action === "ask") return rows({ state: "waiting", ticket: "908172" });
        if (moved) revision = "d".repeat(64);
        return rows({ state: "suggested", fields: statusNotes });
      },
    },
    undefined,
    at,
  );
}

test("MI7 fields explained from an address lead up to what they explain, and go with its offer", async () => {
  // A record's own read, explained from its address.
  const read = "/apps/campaigns/template/a1/templateById.read/~explain?account=self";
  let p = explaining(read);
  try {
    await p.at("fields");
    same(here(), read, "the address of a record's explained read");
  } finally {
    await p.stop();
  }
  // Keeping the page or using the explanation leads up to the list, explained only when used.
  const list = "/apps/campaigns/audience?account=self";
  const explain = "/apps/campaigns/audience/~explain?account=self";
  for (const choice of ["Keep current page", "Use for this visit"]) {
    p = explaining(explain);
    try {
      await p.at("fields");
      same(here(), explain, "the address of the explained list");
      await p.press("Ask Fleet");
      await p.press(choice);
      await p.at("records");
      same(here(), list, choice + ": the list's address");
      const row = p.host.querySelector("li[data-item]")?.textContent ?? "";
      same(row.includes("Available for new journeys"), choice === "Use for this visit", choice + ": the row " + row);
    } finally {
      await p.stop();
    }
  }
  // An offer that changes while Fleet answers leaves nothing at the address to explain.
  p = explaining(explain, true);
  try {
    await p.at("fields");
    await p.press("Ask Fleet");
    await p.at("unavailable");
    same(here(), explain, "the address after the offer changed");
    ok(p.find("Home"), "a way Home");
  } finally {
    await p.stop();
  }
});

test("MI7 Back and Forward move between addresses, also across a reload", async () => {
  const w = world();
  const app = "/apps/campaigns?account=self";
  const kind = "/apps/campaigns/template?account=self";
  const record = "/apps/campaigns/template/a2?account=self";
  let p = campaignsAt(w);
  try {
    await p.press("Campaigns");
    await p.press("Templates");
    await p.press("Letter a2");
    await p.at("record");
    same(here(), record, "the record");
    history.back();
    await p.at("records");
    same(here(), kind, "Back");
    history.forward();
    await p.at("record");
    same(here(), record, "Forward");
    await p.stop();
    // The browser keeps its entries over a reload; the page keeps none.
    p = campaignsAt(w, record);
    await p.at("record");
    history.back();
    await p.at("records");
    same(here(), kind, "Back after a reload");
    history.back();
    await p.at("app");
    same(here(), app, "Back again");
    history.forward();
    await p.at("records");
    same(here(), kind, "Forward after a reload");
    history.forward();
    await p.at("record");
    same(here(), record, "Forward again");
    ok(p.find("Publish"), "the record's own actions");
  } finally {
    await p.stop();
  }
});

test("MI7 signed out, an address asks for sign-in, then lands there, and only on the page's own addresses", async () => {
  const w = world();
  const address = "/apps/campaigns/template/a1?account=self";
  let p = campaignsAt(w, address, [NO_SESSION, { ok: true, value: SESSION }]);
  try {
    await until("sign-in is drawn", () => p.host.dataset.step === "start");
    same(here(), address, "the address while signed out");
    primaries(p.host)[0]!.click();
    await p.at("record");
    same(here(), address, "the address after sign-in");
    ok(p.find("Publish") && p.find("Back"), "the record's screen");
    same(p.log, [], "the address was replaced");
  } finally {
    await p.stop();
  }
  // Another origin's path is never one of the page's addresses: Home opens,
  // and nothing is written to the address.
  const before = here();
  const api = fakeApi({
    currentUser: USER,
    myApps: catalogue([campaigns]),
    myAccounts: rows({ accounts: [{ accountId: "self" }], sessionAccountId: "self" }),
  });
  const q = pageAt("//elsewhere.example/apps/campaigns", "", [NO_SESSION, { ok: true, value: SESSION }], () => api);
  try {
    await until("sign-in is drawn", () => q.host.dataset.step === "start");
    primaries(q.host)[0]!.click();
    await until("home", () => q.host.dataset.step === "home");
    same(here(), before, "the address");
    same(q.log, [], "the address was replaced");
    ok(!api.calls.some((c) => c.includes("interfaceAppForMe")), "a screen of another address was read");
  } finally {
    await q.stop();
  }
});

test("MI7 opened with no session, an address goes through the welcome and sign-in to its own screen, checked anew", async () => {
  const w = world();
  const signedOut: Result<Session>[] = [NO_SESSION, { ok: true, value: SESSION }];
  const address = "/apps/campaigns/template/a1/~consequences/change.archive?account=self";
  // What the address shows a person who is signed in.
  let p = campaignsAt(w, address);
  let shown = "";
  try {
    await p.at("task");
    shown = screen(p.host);
  } finally {
    await p.stop();
  }
  p = campaignsAt(w, address, signedOut, welcomeLoads());
  try {
    await until("sign-in is drawn", () => p.host.dataset.step === "start");
    same(here(), address, "the address while signed out");
    await tap(p.host, "Change the look");
    await tap(p.host, "Back to sign-in");
    await until("sign-in is drawn again", () => p.host.dataset.step === "start");
    same(here(), address, "the address after the welcome");
    same(p.api.calls, [], "what was asked of the API before sign-in");
    primaries(p.host)[0]!.click();
    await until("the address's own screen", () => screen(p.host) === shown);
    same(here(), address, "the address after sign-in");
    same(p.log, [], "the address was replaced");
    ok(
      p.api.calls.some((c) => c.includes("myAccounts")) &&
        p.api.calls.some((c) => c.includes("interfaceAppForMe") && c.includes('"a1"')),
      "the account and the record checked anew: " + p.api.calls,
    );
  } finally {
    await p.stop();
  }
  // Signed in, the address is checked as any other: a record the person may
  // not open is refused, and another of the person's accounts asks first.
  for (const [at, step, title, session, scope] of [
    ["/apps/campaigns/template/locked?account=self", "unavailable", "This page is not available", "self", stamp],
    ["/apps/campaigns/template/a1?account=self", "edit", "Switch account", "second", other],
  ] as const) {
    Object.assign(w, world(), { session, scope });
    p = campaignsAt(w, at, signedOut, welcomeLoads());
    try {
      await until("sign-in is drawn", () => p.host.dataset.step === "start");
      primaries(p.host)[0]!.click();
      await p.at(step);
      same(role(p.host, "title")?.textContent, title, "the screen after sign-in at " + at);
      same(here(), at, "the address after sign-in");
    } finally {
      await p.stop();
    }
  }
  // A path of another origin is none of the page's addresses: through the
  // welcome and sign-in it opens Home, and nothing is written to the address.
  const before = here();
  const api = fakeApi({
    currentUser: USER,
    myApps: catalogue([campaigns]),
    myAccounts: rows({ accounts: [{ accountId: "self" }], sessionAccountId: "self" }),
  });
  const q = pageAt("//elsewhere.example/apps/campaigns/template/a1", "", signedOut, () => api, {
    welcome: welcomeLoads(),
  });
  try {
    await until("sign-in is drawn", () => q.host.dataset.step === "start");
    await tap(q.host, "Change the look");
    await tap(q.host, "Back to sign-in");
    await until("sign-in is drawn again", () => q.host.dataset.step === "start");
    primaries(q.host)[0]!.click();
    await until("home", () => q.host.dataset.step === "home");
    same(here(), before, "the address");
    same(q.log, [], "the address was replaced");
    ok(!api.calls.some((c) => c.includes("interfaceAppForMe")), "a screen of another address was read");
  } finally {
    await q.stop();
  }
});

test("MI7 an address is checked again: another of the person's accounts asks first, a lost one is refused", async () => {
  const w = world();
  const address = "/apps/campaigns/template/a1?account=self";
  const switched = (p: { api: { calls: string[] } }) => p.api.calls.filter((c) => c.includes("accountSwitch"));
  // The session moved to the second account in another tab.
  w.session = "second";
  w.scope = other;
  let p = campaignsAt(w, address);
  try {
    await p.at("edit");
    same(role(p.host, "title")?.textContent, "Switch account", "asked first");
    ok(p.host.textContent?.includes("Example Organization"), "the account the address names");
    same(p.host.querySelector<HTMLInputElement>('input[name="accountId"]:checked')?.value, "self", "the choice");
    same(switched(p), [], "switched without asking");
    same(here(), address, "the address while asking");
    await p.press("Review");
    await p.at("review");
    same(here(), address, "the address while reviewing");
    await p.press("Confirm");
    await p.at("record");
    same(here(), address, "the address in its own account");
    same(switched(p), ['builtin accountSwitch(accountId: "self")'], "one switch");
    same(w.session, "self", "the session's account");
  } finally {
    await p.stop();
  }
  // Cancel keeps the account and goes Home, from the review too.
  w.session = "second";
  p = campaignsAt(w, address);
  try {
    await p.at("edit");
    await p.press("Review");
    await p.at("review");
    await p.press("Cancel");
    await p.at("home");
    same(here(), "/", "Home's address");
    same(switched(p), [], "a switch on Cancel");
  } finally {
    await p.stop();
  }
  // Without the account the address names, it is refused as a missing page is.
  w.members = ["second"];
  p = campaignsAt(w, address);
  try {
    await p.at("unavailable");
    same(switched(p), [], "a switch to an account the person left");
  } finally {
    await p.stop();
  }
  // In its own account again, once access is revoked.
  Object.assign(w, world(), { allowed: false });
  p = campaignsAt(w, address);
  try {
    await p.at("unavailable");
    ok(!p.find("Publish"), "a revoked record's actions");
  } finally {
    await p.stop();
  }
});

test("MI7 an address of another account is refused when no page of Identity holds the switch", async () => {
  const address = "/apps/campaigns/template/a1?account=self";
  const p = campaignsAt({ ...world(), session: "second", scope: other, switchable: false }, address);
  try {
    await p.at("unavailable");
    same(here(), address, "the address it answers");
    same(p.api.calls.filter((c) => c.includes("accountSwitch")), [], "a switch");
  } finally {
    await p.stop();
  }
});

test("MI7 a forbidden record and a missing one get the same answer, with a way Home", async () => {
  const w = world();
  // The screen and its crumbs are the answer. The shell around it is the
  // person's own, their apps and their account: one for every address one
  // person opens, and these two people have apps of their own.
  const answers: string[] = [];
  const pages = { explaining: new Set<string>(), campaigns: new Set<string>() };
  const who = (address: string) => (address.endsWith("/~explain?account=self") ? "explaining" : "campaigns");
  const opened = (address: string) => (who(address) === "explaining" ? explaining(address) : campaignsAt(w, address));
  for (const address of [
    "/apps/campaigns/template/zz9?account=self",
    "/apps/campaigns/template/locked?account=self",
    "/apps/campaigns/template/a1?account=third",
    "/apps/nosuch?account=self",
    "/apps/campaigns/template/a1/nosuch.task?account=self",
    "/apps/campaigns/template/a1/change.publish/more?account=self",
    // Fields are explained only of what the address would open: a record's
    // own task, or a kind's reviewed list, with fields offered.
    "/apps/campaigns/template/zz9/templateById.read/~explain?account=self",
    "/apps/campaigns/template/locked/templateById.read/~explain?account=self",
    "/apps/campaigns/template/a1/nosuch.read/~explain?account=self",
    "/apps/campaigns/audience/zz9/audiences.list/~explain?account=self",
    "/apps/campaigns/template/templatesForAccount.list/~explain?account=self",
    "/apps/campaigns/template/audiences.list/~explain?account=self",
    "/apps/campaigns/nosuch/~explain?account=self",
    "/apps/campaigns/template/a1/~explain?account=self",
  ]) {
    const p = opened(address);
    try {
      await p.at("unavailable");
      await until("the title announced", () => p.host.querySelector('[aria-live="polite"]')?.textContent === "This page is not available");
      pages[who(address)].add(p.host.textContent ?? "");
      answers.push([document.title, ...['nav[aria-label="Breadcrumb"]', "main"].map((s) => p.host.querySelector(s)?.textContent)].join("\n"));
      same(here(), address, "the address it answers");
    } finally {
      await p.stop();
    }
  }
  same([...new Set(answers)].length, 1, "one answer for every address of nothing the person can open");
  same([pages.explaining.size, pages.campaigns.size], [1, 1], "one page for every address of nothing one person can open");
  for (const page of [...pages.explaining, ...pages.campaigns])
    ok(!/zz9|locked|third|nosuch|templateById|audiences|templatesForAccount/.test(page), "the page names what was asked for: " + page);
  for (const address of [
    "/apps/campaigns/template/zz9?account=self",
    "/apps/campaigns/template/zz9/templateById.read/~explain?account=self",
  ]) {
    const p = opened(address);
    try {
      await p.at("unavailable");
      await p.press("Home");
      await p.at("home");
      same(here(), "/", "Home's address from " + address);
    } finally {
      await p.stop();
    }
  }
});

test("MI7 typed text, tokens and email addresses never reach an address or a history entry", async () => {
  const written: string[] = [];
  const { pushState, replaceState } = history;
  history.pushState = function (state, unused, url) {
    written.push(JSON.stringify(state) + " " + String(url));
    return pushState.call(this, state, unused, url);
  };
  history.replaceState = function (state, unused, url) {
    written.push(JSON.stringify(state) + " " + String(url));
    return replaceState.call(this, state, unused, url);
  };
  const p = formSite();
  // Each typed value holds the word Marker, which no identifier can.
  const marked = () =>
    written.concat(location.href, JSON.stringify(history.state)).filter((x) => /Marker|@|access-1|Summer/.test(x));
  try {
    await p.press("Campaigns");
    await p.press("Audiences");
    await p.at("records");
    p.field("filter").value = "Marker filter 0731";
    await p.press("Filter");
    await until("no match", () => !!p.host.textContent?.includes("No matching"));
    p.field("filter").value = "Summ";
    await p.press("Filter");
    await p.press("Summer");
    await p.at("record");
    same(here(), "/apps/campaigns/audience/chosen?account=self", "the record by its identifier");
    await p.press("Edit");
    await p.at("edit");
    p.field("name").value = "Marker name 0731";
    p.field("description").value = "someone@example.test";
    await p.press("Review");
    await p.at("review");
    same(here(), "/apps/campaigns/audience/chosen/campaignSaveAudience.edit?account=self", "the review's address");
    await p.press("Back");
    await p.at("edit");
    await p.press("Cancel");
    await p.at("record");
    await p.press("Back");
    await p.at("records");
    await p.press("Create");
    await p.at("edit");
    p.field("name").value = "Marker created 0731";
    await p.press("Review");
    await p.press("Confirm");
    await p.at("record");
    ok(p.host.textContent?.includes("Marker created 0731"), "the new record's name on its screen");
    const id = String(p.saved[0]?.audienceId);
    same(here(), "/apps/campaigns/audience/" + id + "?account=self", "the new record by its identifier");
    same(marked(), [], "an address or history entry held typed text, a name, a token or an email address");
  } finally {
    history.pushState = pushState;
    history.replaceState = replaceState;
    await p.stop();
  }
});

test("MI7 a form opened from its address returns to its record, from its review too", async () => {
  const form = "/apps/campaigns/audience/chosen/campaignSaveAudience.edit?account=self";
  const record = "/apps/campaigns/audience/chosen?account=self";
  for (const review of [false, true]) {
    const p = formSite({ start: form });
    try {
      await p.at("edit");
      same(p.field("name").value, "Summer", "the record's own values");
      if (review) {
        await p.press("Review");
        await p.at("review");
        same(here(), form, "the review's address");
      }
      await p.press("Cancel");
      await p.at("record");
      same(here(), record, "the record's address");
      ok(p.find("Edit"), "the record's actions");
    } finally {
      await p.stop();
    }
  }
  const p = formSite({ start: form });
  try {
    await p.at("edit");
    p.host.querySelector<HTMLInputElement>('input[value="archived"]')!.click();
    await p.press("Review");
    await p.at("review");
    await p.press("Confirm");
    await p.at("record");
    same(here(), record, "the saved record's address");
    same(p.saved.length, 1, "one save");
    same(p.saved[0]?.audienceId, "chosen", "the record the address names");
  } finally {
    await p.stop();
  }
});

const ownerTask = (intent: string, subject = "ownership", address = false) => ({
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

test("MI7 Back from another of the page's screens to a workspace address opens that address", async () => {
  const w = world();
  const record = "/apps/campaigns/template/a1?account=self";
  // An entry of an earlier visit, then the Screens page opened at its own address.
  history.pushState(null, "", record);
  history.pushState(null, "", "/screens");
  const p = campaignsAt(w, "/screens");
  try {
    await until("the Screens page", () => !!p.host.dataset.step && !["loading", "home"].includes(p.host.dataset.step));
    const step = p.host.dataset.step;
    history.back();
    await p.at("record");
    same(here(), record, "Back");
    ok(p.find("Publish"), "the record's own actions");
    history.forward();
    await until("the Screens page again", () => p.host.dataset.step === step);
    same(here(), "/screens", "Forward");
  } finally {
    await p.stop();
  }
});

test("MI7 a pairing code and an invitation are drawn at their parent's address", async () => {
  const pairing = { id: "fleet.pair", title: "Pair a machine with a one-use code" };
  // Fleet's pairing is on a page of its own.
  const pairs = { ...fleet, pages: [{ id: "pair", name: "Pairing", workflows: [pairing.id] }] };
  const answers: Record<string, ApiAnswer> = {
    myApps: catalogue([fleet]),
    interfaceAppForMe: described(pairs, [], [pairing]),
    fleetPairCode: rows({ code: "QWERTY23" }),
  };
  const workflow = "/apps/fleet/pair/fleet.pair?account=self";
  let p = navigatorAt(answers);
  try {
    await p.press("Fleet");
    await p.press("Pairing");
    await p.press("Pair a machine with a one-use code");
    await p.at("pair");
    same(here(), workflow, "the workflow's address");
    await p.press("Get a code");
    await p.at("code");
    ok(p.host.textContent?.includes("QWERTY23"), "the code on screen");
    same(here(), workflow, "the code's address");
    ok(!JSON.stringify(history.state).includes("QWERTY23"), "the code in history");
  } finally {
    await p.stop();
  }
  p = navigatorAt(answers, undefined, workflow);
  try {
    await p.at("pair");
    ok(!p.host.textContent?.includes("QWERTY23"), "a reload showed the code again");
  } finally {
    await p.stop();
  }
  const owned = {
    ...identity,
    ownerRevision: "position",
    ownerRoles: [
      { subject: "instance", label: "Instance Owner" },
      { subject: "organization", label: "Organization Owner" },
    ],
  };
  const settings = "/apps/identity/~ownership?account=self";
  const invite = {
    myApps: catalogue([owned]),
    interfaceAppForMe: described(owned, [ownerTask("assign", "organization", true)]),
  };
  const owner = async (body: Record<string, unknown>) =>
    body.action === "settings" ? { revision: "position", instance: true, choose: true } : undefined;
  p = navigatorAt(invite, owner);
  try {
    await p.at("ownership");
    same(here(), settings, "owner settings");
    await p.press("Reviewed assign");
    await p.at("edit");
    same(here(), settings, "the invitation's form");
    p.host.querySelector<HTMLInputElement>('input[name="email"]')!.value = "invitee@example.test";
    await p.press("Review");
    await p.at("review");
    same(here(), settings, "the invitation's review");
    ok(!JSON.stringify(history.state).includes("@"), "the recipient in history");
  } finally {
    await p.stop();
  }
  p = navigatorAt(invite, owner, settings);
  try {
    await p.at("ownership");
    ok(!p.host.textContent?.includes("invitee"), "a reload kept the recipient");
  } finally {
    await p.stop();
  }
});
