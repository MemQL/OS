// Every screen of the workspace is drawn inside the shell: Home, each app,
// kind, page, record and action, with the person's menu in the banner, the
// person's apps beside the screen and the breadcrumbs above it. Home lists
// each app with its kinds, and each screen's heading and tab name it.
import { test, ok, same } from "./harness";
import { fakeApi, fakeScreens, later, rows, settled, unreachable, type ApiAnswer } from "./fakes";
import { allowance } from "./allowance";
import { menuItem as item, own, parts, role } from "./fixtures";
import { PAUSE_MS } from "../src/flow/gate";
import { describe, destination } from "../src/flow/actions";
import { checks, type Description } from "../src/flow/destinations";
import type { Reply } from "../src/flow/ownership";
import type { ApiOutcome, Result } from "../src/ports";
import { navigatorAt, catalogue, described, summary, listTask, audienceList, until, formSite, noticeText, stamp, USER } from "./signedin.test";

const campaigns = summary("campaigns", "Campaigns");
const fleet = summary("fleet", "Fleet");
const deployables = summary("deployables", "Deployables");
const brand = " · MemQL OS";

const audienceRead = {
  id: "audienceById.read",
  operation: "audienceById",
  channel: "query",
  subject: "audience",
  intent: "read",
  shape: "one",
  effect: "Read the selected audience.",
  inputs: [{ name: "audienceId", source: "record", type: "string", required: true }],
  outputs: ["id", "name", "description", "status", "confirmation"],
};
const publish = {
  id: "change.publish",
  operation: "change",
  channel: "adapter",
  subject: "template",
  intent: "publish",
  effect: "Publish the selected template.",
  confirm: true,
  inputs: [],
};
const readiness = {
  id: "campaignSendingReadiness.check",
  operation: "campaignSendingReadiness",
  channel: "adapter",
  subject: "delivery",
  intent: "check",
  effect: "Check whether this organization can send mail.",
  inputs: [],
};
const machines = { ...listTask, id: "fleetMachines.list", operation: "fleetMachines", channel: "builtin", subject: "machine", effect: "List machines." };
const pause = { ...publish, id: "fleetPause.pause", operation: "fleetPause", subject: "machine", intent: "pause", effect: "Pause the selected machine." };

const campaignKinds = [
  { id: "audience", name: "audience", plural: "audiences", list: "audiences.list", read: "audienceById.read", title: "name" },
  { id: "template", name: "template", plural: "templates", list: "templatesForAccount.list", title: "name" },
];
const campaignPages = [{ id: "delivery", name: "Delivery", tasks: [readiness.id] }];
const fleetKinds = [{ id: "machine", name: "machine", plural: "machines", list: "fleetMachines.list", title: "name" }];
const names = (list: { id: string; name: string; plural?: string }[]) => list.map(({ id, name, plural }) => (plural ? { id, name, plural } : { id, name }));

/** The person's apps as the directory lists them, under the access scope given. */
const directoryOf = (scope = stamp) =>
  catalogue(
    [
      { ...campaigns, kinds: names(campaignKinds), pages: names(campaignPages) },
      { ...fleet, kinds: names(fleetKinds) },
      { ...deployables, kinds: [{ id: "website", name: "website", plural: "websites" }] },
    ],
    scope,
  );

/**
 * The person's workspace: Campaigns with two kinds and a page, Fleet with its
 * machines, and Deployables, which has a page of its own. More answers, when
 * given, take the place of these.
 */
function workspaceAt(start?: string, more: Record<string, ApiAnswer> = {}) {
  return navigatorAt(
    {
      myApps: directoryOf(),
      interfaceAppForMe: (args) =>
        args.app === "campaigns"
          ? described(
              { ...campaigns, kinds: campaignKinds, pages: campaignPages },
              [listTask, audienceList, readiness, ...(args.recordId ? [audienceRead, publish] : [])],
            )
          : args.app === "fleet"
            ? described({ ...fleet, kinds: fleetKinds, pages: [] }, [machines, ...(args.recordId ? [pause] : [])])
            : args.app === "deployables"
              ? described({ ...deployables, kinds: [{ id: "website", name: "website", plural: "websites", list: websites.id, title: "label" }], pages: [] }, [websites])
              : { kind: "refused", code: "PermissionDenied", reference: "" },
      templatesForAccount: rows({ id: "v1:campaigns:template:a1", name: "Letter a1", status: "draft" }),
      audiences: rows({ id: "chosen", name: "Summer", status: "active" }),
      audienceById: rows({ id: "chosen", name: "Summer", description: "", status: "active", confirmation: "none" }),
      fleetMachines: rows({ machines: [{ agent: { ID: "m1" }, name: "Studio Mac" }] }),
      deployableInventory: rows({ records: [{ id: "shop", label: "Shop" }] }),
      ...more,
    },
    undefined,
    start,
  );
}

/** The shell's parts, failing when one is missing. */
function shell(host: HTMLElement, where: string) {
  const banner = [...host.querySelectorAll("header")].filter((h) => !h.closest("main, nav, section, article, aside"));
  same(banner.length, 1, where + ": banners");
  const apps = host.querySelector<HTMLElement>('nav[aria-label="Apps"]');
  const crumbs = host.querySelector<HTMLElement>('nav[aria-label="Breadcrumb"]');
  ok(apps && crumbs, where + ": a navigation is missing");
  same(host.querySelectorAll("main").length, 1, where + ": mains");
  ok(host.querySelector("a")?.classList.contains("mi-skip"), where + ": the skip link is not first");
  same(host.querySelectorAll('[aria-live="polite"]').length, 1, where + ": live regions");
  ok(banner[0]!.querySelector('button[aria-haspopup="menu"]'), where + ": no person's menu");
  same(banner[0]!.querySelector(".mi-account")?.textContent, "Example Organization", where + ": the account");
  const levels = [...crumbs!.querySelectorAll("ol > li")].map((l) => l.textContent);
  const linked = [...crumbs!.querySelectorAll("ol > li")].map((l) => !!l.querySelector("a[href]"));
  same(linked, levels.map((_, i) => i < levels.length - 1), where + ": the levels that are links");
  same(crumbs!.querySelector('[aria-current="page"]')?.textContent, levels.at(-1), where + ": the current level");
  const facts = [...host.querySelectorAll(".mi-facts dt")].map((d) => d.textContent);
  ok(!facts.includes("Location"), where + ": a Location fact");
  return { apps: apps!, levels, current: [...apps!.querySelectorAll('[aria-current="page"]')].map((a) => a.textContent) };
}
const heading = (host: HTMLElement) => role(host, "title")?.textContent;
/** The person's menu, opened, and its item with the words. */
function menuItem(host: HTMLElement, label: string) {
  const found = item(host, label);
  ok(found, "the person's menu has no " + label);
  return found!;
}

// The tests below change history about 80 times; they wait only when the
// browser would not allow that many now.
test("MI7 workspace: the shell's walks wait until the browser allows their history changes", () => allowance(80));

test("MI7 workspace: every screen, from Home down to an action and a page that is not there, has the banner, the navigation and the breadcrumbs", async () => {
  const p = workspaceAt();
  try {
    await p.at("home");
    same(shell(p.host, "Home").levels, ["Home"], "Home's levels");
    same(shell(p.host, "Home").current, ["Home"], "Home's entry");
    await p.press("Campaigns");
    await p.at("app");
    let s = shell(p.host, "the app");
    same(s.levels, ["Home", "Campaigns"], "the app's levels");
    same(s.current, ["Campaigns"], "the app's entry");
    same(
      [...s.apps.querySelectorAll("a")].map((a) => [a.textContent, a.getAttribute("href")]),
      [
        ["Home", "/"],
        ["Campaigns", "/apps/campaigns?account=self"],
        ["Audiences", "/apps/campaigns/audience?account=self"],
        ["Templates", "/apps/campaigns/template?account=self"],
        ["Delivery", "/apps/campaigns/delivery?account=self"],
        ["Fleet", "/apps/fleet?account=self"],
        ["Deployables", "/apps/deployables?account=self"],
      ],
      "the person's apps and the open app's kinds and pages",
    );
    await p.press("Templates");
    await p.at("records");
    s = shell(p.host, "a kind");
    same(s.levels, ["Home", "Campaigns", "Templates"], "the kind's levels");
    same(s.current, ["Templates"], "the kind's entry");
    await p.press("Letter a1");
    await p.at("record");
    s = shell(p.host, "a record");
    same(s.levels, ["Home", "Campaigns", "Templates", "Letter a1"], "the record's levels");
    same(
      [...s.apps.querySelectorAll('[aria-current="true"]')].map((a) => a.textContent),
      ["Templates"],
      "the entry that holds the record",
    );
    await p.press("Publish");
    await p.at("task");
    s = shell(p.host, "an action");
    same(s.levels, ["Home", "Campaigns", "Templates", "Letter a1", "Publish Letter a1"], "the action's levels");
    // A level opens its screen in place.
    const kind = [...p.host.querySelectorAll<HTMLAnchorElement>('nav[aria-label="Breadcrumb"] a')].find((a) => a.textContent === "Templates")!;
    kind.click();
    await p.at("records");
    same(location.pathname + location.search, "/apps/campaigns/template?account=self", "the address a level opened");
    same(heading(p.host), "Templates", "the screen a level opened");
  } finally {
    await p.stop();
  }
  const gone = workspaceAt("/apps/campaigns/nothing?account=self");
  try {
    await gone.at("unavailable");
    same(shell(gone.host, "a page that is not there").levels, ["Home", "This page is not available"], "its levels");
  } finally {
    await gone.stop();
  }
});

test("MI7 workspace: Home lists each app the person may use with its kinds as links, each landing on its kind's screen; Deployables' page of its own has one action", async () => {
  const p = workspaceAt();
  try {
    await p.at("home");
    await until("the apps listed", () => !!p.host.querySelector("li[data-item] .mi-links"));
    const items = [...p.host.querySelectorAll<HTMLElement>("main li[data-item]")];
    same(
      items.map((i) => [
        i.querySelector(".mi-item-label")?.textContent,
        [...i.querySelectorAll(".mi-links a")].map((a) => [a.textContent, a.getAttribute("href")]),
      ]),
      [
        ["Campaigns", [["Audiences", "/apps/campaigns/audience?account=self"], ["Templates", "/apps/campaigns/template?account=self"]]],
        ["Fleet", [["Machines", "/apps/fleet/machine?account=self"]]],
        ["Deployables", [["Websites", "/apps/deployables/website?account=self"]]],
      ],
      "each app with its kinds",
    );
    // Deployables' page of its own is opened by Home's one action, and by no link.
    await until("Deployables' own action", () => own(p.host, '[data-action="deployables"]').length === 1);
    same(p.host.querySelectorAll('a[href="/deployables"]').length, 0, "links to Deployables' page of its own");
    const actions = own<HTMLButtonElement>(p.host, "main [data-action]").map((b) => b.dataset.action);
    for (const gone of ["screens", "look", "sign-out"]) ok(!actions.includes(gone), "Home still shows its own " + gone);
    const link = (label: string) => [...p.host.querySelectorAll<HTMLAnchorElement>("main .mi-links a")].find((a) => a.textContent === label)!;
    link("Templates").click();
    await p.at("records");
    same(heading(p.host), "Templates", "the kind a link opened");
    same(location.pathname + location.search, "/apps/campaigns/template?account=self", "its address");
    same(shell(p.host, "a kind from Home").levels, ["Home", "Campaigns", "Templates"], "its levels");
    history.back();
    await p.at("home");
    await until("the apps listed again", () => !!link("Machines"));
    link("Machines").click();
    await until("the machines", () => heading(p.host) === "Machines");
    same(p.host.dataset.step, "records", "the machines' screen");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: the person's menu opens Appearance and the Screens gallery, and Back returns; Sign out signs out from any screen", async () => {
  const p = workspaceAt();
  try {
    await p.at("home");
    // Each page of its own opens in place of the workspace, whose screen Back returns to.
    for (const [label, path, screen] of [
      ["Appearance", "/look", "os/look"],
      ["Screens", "/screens", "os/screens"],
    ] as const) {
      same(menuItem(p.host, label).getAttribute("href"), path, label + "'s address");
      menuItem(p.host, label).click();
      await until(label + " opened", () => p.address.pathname === path && p.host.dataset.step !== "home");
      await until(label + "'s view read", () => p.api.calls.includes(`builtin interfaceViewRead(accountId: "self", screen: "${screen}")`));
      history.back();
      await p.at("home");
      ok(p.host.querySelector('nav[aria-label="Apps"]'), "Home without its shell after Back from " + label);
    }
    await p.press("Campaigns");
    await p.at("app");
    p.ports.clock.advance(PAUSE_MS);
    menuItem(p.host, "Sign out").click();
    await until("the signed-out screen", () => heading(p.host) === "You're signed out");
    same(p.ports.calls.filter((c) => c === "identity.logout").length, 1, "logouts");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: each screen's heading and tab name the app, the kind, the page, the record and the action, and the change is announced", async () => {
  const p = workspaceAt();
  const live = () => p.host.querySelector<HTMLElement>('[aria-live="polite"]')?.textContent;
  try {
    await p.at("home");
    const named = async (what: string, words: string) => {
      await until(what + " is " + words, () => heading(p.host) === words && document.title === words + brand);
      await until(what + " announced", () => live() === words);
      same(document.activeElement, role(p.host, "title"), what + ": the focus");
    };
    await p.press("Campaigns");
    await named("the app", "Campaigns");
    await p.press("Delivery");
    await named("a page", "Delivery");
    await p.press("Check");
    await named("an action on a page", "Check Delivery");
    history.back();
    await p.at("actions");
    history.back();
    await p.press("Audiences");
    await named("a kind", "Audiences");
    await p.press("Summer");
    await named("a record", "Summer");
    await p.press("View audience");
    await named("a read of the record", "View Summer");
  } finally {
    await p.stop();
  }
  for (const [at, words, levels] of [
    ["/apps/campaigns/audience/chosen?account=self", "Summer", ["Home", "Campaigns", "Audiences", "Summer"]],
    ["/apps/fleet/machine/m1?account=self", "Machine", ["Home", "Fleet", "Machines", "Machine"]],
  ] as const) {
    const q = workspaceAt(at);
    try {
      await until(at + " is named " + words, () => heading(q.host) === words);
      same(document.title, words + brand, at + ": the tab");
      same(shell(q.host, at).levels, levels, at + ": its levels");
    } finally {
      await q.stop();
    }
  }
});

// Deployables' websites as the app declares them: a site's details and its
// reports are two reads of one record.
const websites = { ...listTask, id: "deployableInventory.list", operation: "deployableInventory", channel: "builtin", subject: "website", effect: "List websites." };
const siteRead = (operation: string, subject: string) => ({
  id: operation + ".read",
  operation,
  channel: "builtin",
  subject,
  intent: "read",
  shape: "one",
  effect: "Review the " + subject + ".",
  inputs: [],
});

test("MI7 workspace: two reads of one record are headed and tabbed apart, each by the record's name", async () => {
  const p = navigatorAt(
    {
      myApps: catalogue([deployables]),
      interfaceAppForMe: (args) =>
        described(
          deployables,
          args.recordId ? [websites, siteRead("deployableDetails", "website"), siteRead("deployableHealth", "website reports")] : [websites],
        ),
      deployableInventory: rows({ records: [{ id: "one", label: "Summer" }] }),
    },
  );
  try {
    await until("Deployables listed on Home", () => !!p.host.querySelector('li[data-item="deployables"] [data-item-action]'));
    await p.press("Deployables");
    await p.at("app");
    await p.press("Websites");
    await p.at("records");
    await p.press("Summer");
    await p.at("record");
    const headings: string[] = [],
      tabs: string[] = [];
    for (const [label, words] of [
      ["View website", "View Summer"],
      ["View website reports", "View Summer reports"],
    ] as const) {
      await p.press(label);
      await until(label + " is headed " + words, () => heading(p.host) === words);
      headings.push(heading(p.host)!);
      tabs.push(document.title);
      history.back();
      await p.at("record");
    }
    same(headings, ["View Summer", "View Summer reports"], "the reads' headings");
    same(tabs, ["View Summer" + brand, "View Summer reports" + brand], "the reads' tab names");
  } finally {
    await p.stop();
  }
});

// What a record of each kind offers its owner, by subject and intent, as the
// apps here declare it.
const recordActions: [string, { id: string; name: string; plural: string }, [string, string][]][] = [
  [
    "deployables",
    { id: "website", name: "website", plural: "websites" },
    [
      ["website", "read"],
      ["website reports", "read"],
      ["website section", "read"],
      ["website change", "apply"],
    ],
  ],
  [
    "campaigns",
    { id: "audience", name: "audience", plural: "audiences" },
    [
      ["audience", "read"],
      ["audience", "size"],
      ["audience", "subscribers"],
      ["audience", "edit"],
    ],
  ],
  [
    "campaigns",
    { id: "template", name: "template", plural: "templates" },
    [
      ["template", "read"],
      ["template", "save"],
      ["template", "publish"],
      ["template", "archive"],
      ["template", "restore"],
      ["template", "classify"],
    ],
  ],
  [
    "campaigns",
    { id: "sender", name: "sender", plural: "senders" },
    [
      ["sender", "read"],
      ["sender", "edit"],
    ],
  ],
  [
    "campaigns",
    { id: "journey", name: "journey", plural: "journeys" },
    [
      ["journey", "read"],
      ["journey", "count"],
      ["journey", "activate"],
      ["journey", "pause"],
      ["journey", "archive"],
    ],
  ],
  [
    "branding",
    { id: "kit", name: "brand kit", plural: "brand kits" },
    [
      ["brand kit", "read"],
      ["brand outputs", "selected"],
      ["brand kit", "default"],
      ["brand kit", "archive"],
    ],
  ],
  [
    "fleet",
    { id: "machine", name: "machine", plural: "machines" },
    [
      ["machine", "pause"],
      ["machine", "private"],
      ["machine", "revoke"],
      ["machine", "rename"],
    ],
  ],
];

test("MI7 workspace: no two actions of a record share a heading, and each read names the record", async () => {
  for (const [app, kind, actions] of recordActions) {
    const list = { ...listTask, id: kind.id + "List.list", operation: kind.id + "List", subject: kind.name, effect: "List " + kind.plural + "." };
    const offered = actions.map(([subject, intent], i) => ({
      id: kind.id + i + "." + intent,
      operation: kind.id + i,
      channel: "adapter",
      subject,
      intent,
      effect: "Act on the " + subject + ".",
      inputs: [],
    }));
    const api = fakeApi({
      interfaceAppForMe: (args) =>
        described({ ...summary(app, app), kinds: [{ ...kind, list: list.id, title: "name" }], pages: [] }, args.recordId ? [list, ...offered] : [list]),
    });
    const record = { recordId: "one", recordType: kind.id };
    const [a, selected] = await Promise.all([describe(checks, api, app, stamp), describe(checks, api, app, stamp, record)]);
    ok(a && selected, kind.name + ": no answer");
    const at = { app, place: kind.id, record, recordLabel: "Summer" };
    // A change with consequences is reached by its own group.
    const headings = offered.map(
      (t) => (destination(a, { ...at, task: t.id }, selected) ?? destination(a, { ...at, task: t.id, sensitive: true }, selected))?.title,
    );
    ok(headings.every(Boolean), `a ${kind.name}'s action has no screen: ${headings.join(", ")}`);
    same(new Set(headings).size, headings.length, `a ${kind.name}'s actions share a heading: ${headings.join(", ")}`);
    offered.forEach((t, i) => {
      if (t.intent === "read") ok(headings[i]!.includes("Summer"), `a ${kind.name}'s read is headed ${headings[i]}`);
    });
  }
});

test("MI7 workspace: two reads of one page are headed by their own words", async () => {
  const read = (operation: string, subject: string) => ({
    id: operation + ".read",
    operation,
    channel: "query",
    subject,
    intent: "read",
    effect: "Review your " + subject + ".",
    inputs: [],
  });
  const reads = [read("authSessionsForSelf", "sessions"), read("authSessionsForSelfIncludingRevoked", "session history")];
  const api = fakeApi({
    interfaceAppForMe: described({ ...summary("identity", "Identity"), kinds: [], pages: [{ id: "sessions", name: "Sessions", tasks: reads.map((r) => r.id) }] }, reads),
  });
  const a = await describe(checks, api, "identity", stamp);
  ok(a, "no answer");
  same(
    reads.map((r) => destination(a, { app: "identity", place: "sessions", task: r.id })?.title),
    ["View sessions", "View session history"],
    "the reads' headings",
  );
});

test("MI7 workspace: Sign out while Home loads signs out once, and Home's reads that answer late draw nothing over the signed-out screen", async () => {
  const user = later<ApiOutcome>(),
    apps = later<ApiOutcome>(),
    logout = later<Result<null>>();
  const p = navigatorAt({ currentUser: () => user.call(), myApps: () => apps.call() });
  p.ports.identity.logout = () => {
    p.ports.calls.push("identity.logout");
    return logout.call();
  };
  const logouts = () => p.ports.calls.filter((c) => c === "identity.logout").length;
  try {
    await until("Home's loading step in the shell", () => p.host.dataset.step === "loading" && !!p.host.querySelector('nav[aria-label="Apps"]'));
    menuItem(p.host, "Sign out").click();
    await until("the logout call", () => logouts() === 1);
    // A second press while the call is out does nothing.
    menuItem(p.host, "Sign out").click();
    for (let i = 0; i < 5; i++) await settled();
    same(logouts(), 1, "logouts while the call is out");
    logout.answer({ ok: true, value: null });
    await until("the signed-out screen", () => heading(p.host) === "You're signed out");
    user.answer(USER);
    apps.answer(catalogue([campaigns]));
    for (let i = 0; i < 10; i++) await settled();
    same(heading(p.host), "You're signed out", "the screen once Home's reads answered");
    ok(!p.host.querySelector('nav[aria-label="Apps"], header button[aria-haspopup="menu"]'), "the shell drawn over the signed-out screen");
    same(p.address.pathname, "/signed-out", "the address");
    same(logouts(), 1, "logouts");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: a sign-out that fails while Home loads is told on a page Home's late reads leave in place, and Back returns to Home", async () => {
  const user = later<ApiOutcome>(),
    apps = later<ApiOutcome>();
  let first = true;
  // The directory read Home starts with is held; a later one answers at once.
  const p = navigatorAt({
    currentUser: () => user.call(),
    myApps: () => (first ? ((first = false), apps.call()) : catalogue([campaigns])),
  });
  p.ports.identity.logout = () => {
    p.ports.calls.push("identity.logout");
    return Promise.resolve(unreachable());
  };
  try {
    await until("Home's loading step in the shell", () => p.host.dataset.step === "loading" && !!p.host.querySelector('nav[aria-label="Apps"]'));
    menuItem(p.host, "Sign out").click();
    await until("the failure is told", () => heading(p.host) === "Unable to sign out");
    same(role(p.host, "lead")?.textContent, noticeText("os/home", "problem", "unreachable"), "the failure's words");
    user.answer(USER);
    apps.answer(catalogue([campaigns]));
    for (let i = 0; i < 10; i++) await settled();
    same(heading(p.host), "Unable to sign out", "the page once Home's reads answered");
    same(p.address.pathname, "/", "the address");
    await p.press("Back");
    await p.at("home");
    await until("the person's apps", () => !!p.find("Campaigns"));
    same(p.ports.calls.filter((c) => c === "identity.logout").length, 1, "logouts");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: a form names its record, its review has no Location, and both are inside the shell", async () => {
  const p = formSite();
  try {
    await p.enter(true);
    await p.at("edit");
    same(heading(p.host), "Edit Summer", "the form's heading");
    same(shell(p.host, "the form").levels, ["Home", "Campaigns", "Audiences", "Summer", "Edit Summer"], "the form's levels");
    p.field("name").value = "Autumn";
    await p.press("Review");
    await p.at("review");
    shell(p.host, "the review");
  } finally {
    await p.stop();
  }
});

// The tests below change history about 40 times more.
test("MI7 workspace: the walks below wait until the browser allows their history changes", () => allowance(40));

/** The entry of the person's apps with the words. */
const navLink = (host: HTMLElement, label: string) =>
  [...host.querySelectorAll<HTMLAnchorElement>('nav[aria-label="Apps"] a')].find((a) => a.textContent === label)!;
const logoutsOf = (p: ReturnType<typeof navigatorAt>) => p.ports.calls.filter((c) => c === "identity.logout").length;
/** The page's logout call, held until the test answers it. */
function heldLogout(p: ReturnType<typeof navigatorAt>) {
  const out = later<Result<null>>();
  p.ports.identity.logout = () => {
    p.ports.calls.push("identity.logout");
    return out.call();
  };
  return out;
}
/** The controls that act: the screen's, the shell's places and levels, and the person's menu's items. */
const acting = (host: HTMLElement) => [...host.querySelectorAll<HTMLElement>("main :is(a[href], button), nav a, [role=menuitem]")];

test("MI7 workspace: the Apps navigation lists Deployables as every other app: its entry opens its screen, with its kinds inside it", async () => {
  const p = workspaceAt();
  try {
    await p.at("home");
    await until("Deployables in the navigation", () => !!navLink(p.host, "Deployables"));
    same(navLink(p.host, "Deployables").getAttribute("href"), "/apps/deployables?account=self", "its entry's address");
    navLink(p.host, "Deployables").click();
    await p.at("app");
    same(heading(p.host), "Deployables", "the screen its entry opened");
    same(location.pathname + location.search, "/apps/deployables?account=self", "its address");
    same(shell(p.host, "Deployables").current, ["Deployables"], "the entry marked current");
    const entry = navLink(p.host, "Deployables").closest("li")!;
    same(
      [...entry.querySelectorAll(":scope ul a")].map((a) => [a.textContent, a.getAttribute("href")]),
      [["Websites", "/apps/deployables/website?account=self"]],
      "its kinds, inside its entry",
    );
    same(p.host.querySelectorAll('a[href="/deployables"]').length, 0, "links to its page of its own");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: at a phone's width the person's menu opens inside the page, with a short account name and a long one", async () => {
  for (const name of ["Acme", "Example Organization Name"]) {
    const p = navigatorAt({
      myApps: catalogue([campaigns]),
      myAccounts: rows({ accounts: [{ accountId: "self", name, primary: true, role: "owner" }], sessionAccountId: "self" }),
    });
    try {
      await p.at("home");
      await until("the account's name", () => p.host.querySelector(".mi-account")?.textContent === name);
      for (const width of [320, 375]) {
        p.host.style.setProperty("inline-size", width + "px");
        menuItem(p.host, "Sign out");
        const box = p.host.getBoundingClientRect();
        const items = [...p.host.querySelectorAll<HTMLElement>('[role="menuitem"]')];
        same(items.length, 3, `${width}, ${name}: the menu's items`);
        for (const i of items) {
          const r = i.getBoundingClientRect();
          ok(r.left >= box.left && r.right <= box.right, `${width}, ${name}: ${i.textContent} lies at ${r.left}..${r.right}, the page at ${box.left}..${box.right}`);
        }
        p.host.querySelector<HTMLButtonElement>('header button[aria-haspopup="menu"]')!.click();
      }
    } finally {
      await p.stop();
    }
  }
});

/**
 * What a drawing inside the shell lays out: its frame, the options named,
 * each region with the roles it draws but the person's apps, which the
 * Screens page does not read, and the widths of the navigation, the page and
 * the column.
 */
function layoutOf(host: HTMLElement, options: readonly string[]) {
  const width = (selector: string) => host.querySelector<HTMLElement>(selector)?.offsetWidth ?? -1;
  return {
    frame: host.dataset.frame,
    options: options.map((o) => host.dataset[o]),
    regions: [...host.querySelectorAll<HTMLElement>(".mi-frame > [data-region]")].map((r) => [
      r.dataset.region,
      [...(r.querySelector(".mi-column") ?? r).children].map((c) => (c as HTMLElement).dataset.role).filter((x) => x !== "collection"),
    ]),
    widths: [width(".mi-places"), width(".mi-page"), width("main .mi-column")],
  };
}

/** Picks the screen in the Screens page's choice of screens. */
function pickScreen(host: HTMLElement, screen: string) {
  const select = host.querySelector<HTMLSelectElement>('select[name="screen"]');
  if (!select) return host.querySelector<HTMLInputElement>(`input[name="screen"][value="${screen}"]`)!.click();
  select.value = screen;
  select.dispatchEvent(new Event("change", { bubbles: true }));
}

test("MI7 workspace: the Screens page previews a version of Home as the workspace draws it: their frames, regions, options and widths agree", async () => {
  const starters = parts.versions["os/home"]!;
  for (const made of starters.filter((m) => ["centered-plain", "split-brand-end", "top-bar-centered", "full-backdrop"].includes(m.origin.choices["name"]!))) {
    const name = made.origin.choices["name"]!;
    const instance = fakeScreens();
    // Home's versions are its starters, each in the frame its recipe gives it.
    const versions = instance.versions("os/home");
    versions.splice(0, versions.length, ...starters.map((m) => ({ id: m.id, arrangement: m.arrangement as unknown as Record<string, unknown>, made: "starter" as const, name: m.origin.choices["name"]!, likes: 0, dislikes: 0, mine: "" })));
    const views = instance.answers["interfaceViewRead"] as (args: Record<string, string | number>) => ApiOutcome;
    const answers: Record<string, ApiAnswer> = {
      ...instance.answers,
      myApps: catalogue([campaigns]),
      // Home in use is drawn in the version.
      interfaceViewRead: (args) => {
        const answer = views(args) as { kind: "rows"; rows: Record<string, unknown>[] };
        if (args["screen"] === "os/home") Object.assign(answer.rows[0]!, { version: made.id, arrangement: made.arrangement });
        return answer;
      },
    };
    const p = navigatorAt(answers);
    try {
      await p.at("home");
      await until(name + ": the person's apps", () => !!p.host.querySelector("main li[data-item]"));
      const options = Object.keys(made.arrangement.options);
      const used = layoutOf(p.host, options);
      same(used.frame, made.arrangement.frame, name + ": the frame in use");
      menuItem(p.host, "Screens").click();
      await until(name + ": the Screens page", () => p.host.dataset.step === "manage");
      p.ports.clock.advance(PAUSE_MS);
      pickScreen(p.host, "os/home");
      const preview = () => p.host.querySelector<HTMLElement>(`li[data-item="${made.id}"] .mi-preview > .mi`);
      await until(name + ": its preview", () => !!preview()?.querySelector("main .mi-column [data-role=title]"));
      same(layoutOf(preview()!, options), used, name + ": the preview, and the drawing in use");
      // The preview is laid out in its box as every preview is, shell and all.
      same(getComputedStyle(preview()!).position, "absolute", name + ": the preview's placing");
      ok(!p.host.querySelector('.mi-preview [id="mi-main"], .mi-preview [id="mi-person"]'), name + ": a preview's shell takes the page's ids");
    } finally {
      await p.stop();
    }
  }
});

test("MI7 workspace: while a sign-out from an app's screen is out, the screen and the shell say they are busy and do nothing, and its failure is told over what Back opened meanwhile", async () => {
  const p = workspaceAt();
  const logout = heldLogout(p);
  try {
    await p.at("home");
    await p.press("Campaigns");
    await p.at("app");
    p.ports.clock.advance(PAUSE_MS);
    menuItem(p.host, "Sign out").click();
    await until("the logout call", () => logoutsOf(p) === 1);
    await until("the page says it is busy", () => p.host.getAttribute("aria-busy") === "true");
    const held = acting(p.host);
    ok(held.length >= 8, "controls held: " + held.length);
    for (const c of held) same(c.getAttribute("aria-disabled"), "true", `${c.textContent} while the call is out`);
    same(getComputedStyle(navLink(p.host, "Fleet")).cursor, "not-allowed", "a place's pointer while the call is out");
    same(getComputedStyle(p.find("Audiences")!).cursor, "not-allowed", "a control's pointer while the call is out");
    // A place of the shell, a control of the screen and the menu's items do nothing.
    navLink(p.host, "Fleet").click();
    p.find("Audiences")!.click();
    menuItem(p.host, "Screens").click();
    menuItem(p.host, "Sign out").click();
    for (let i = 0; i < 5; i++) await settled();
    same([heading(p.host), location.pathname + location.search], ["Campaigns", "/apps/campaigns?account=self"], "the screen after the presses");
    same(logoutsOf(p), 1, "logouts after a second Sign out");
    // Back is the browser's: it opens Home, which is held as well.
    history.back();
    await p.at("home");
    await until("Home's controls held", () => acting(p.host).some((c) => c.closest("main")) && acting(p.host).every((c) => c.getAttribute("aria-disabled") === "true"));
    logout.answer(unreachable());
    await until("the failure is told", () => heading(p.host) === "Unable to sign out");
    same(role(p.host, "lead")?.textContent, noticeText("os/home", "problem", "unreachable"), "the failure's words");
    for (let i = 0; i < 10; i++) await settled();
    same(heading(p.host), "Unable to sign out", "the page once everything answered");
    ok(!p.host.hasAttribute("aria-busy"), "the page still says it is busy");
    ok(acting(p.host).every((c) => c.getAttribute("aria-disabled") !== "true"), "a control still says it is disabled");
    // Still signed in: Back leads Home, and the person's apps open.
    await p.press("Back");
    await p.at("home");
    navLink(p.host, "Fleet").click();
    await until("Fleet opened", () => heading(p.host) === "Fleet");
    same(logoutsOf(p), 1, "logouts");
  } finally {
    await p.stop();
  }
});

// Identity, with the owner's settings, as an owner's account holds it.
const identity: Description = {
  id: "identity",
  name: "Identity",
  purpose: "Manage settings.",
  tasks: [
    {
      id: "ownership.ownership.snooze",
      intent: "snooze",
      subject: "ownership",
      channel: "identity",
      operation: "ownership",
      adapter: "ownerSettings",
      label: "Remind me later",
      effect: "Approved effect of snooze.",
      shape: "one",
      outputs: ["instance", "organization"],
      confirm: false,
      inputs: [],
    },
  ],
  workflows: [],
  revision: "version",
  ownerRevision: "position",
  ownerRoles: [
    { subject: "instance", label: "Instance Owner" },
    { subject: "organization", label: "Organization Owner" },
  ],
};

test("MI7 workspace: an owner's reminder that comes after a sign-out from an app's screen failed opens nothing over the failure, and waits for Home", async () => {
  const settings = later<Reply | undefined>();
  // Once Home's read is answered, the ownership page's own reads are answered
  // at once; the reminder, once presented, stays on the page.
  let answered: Reply | undefined;
  let presented = 0;
  const p = navigatorAt(
    {
      myApps: catalogue([{ ...campaigns, kinds: names(campaignKinds), pages: names(campaignPages) }, { ...fleet, kinds: names(fleetKinds) }, identity]),
      interfaceAppForMe: (args) =>
        args.app === "identity"
          ? described(identity, identity.tasks)
          : args.app === "campaigns"
            ? described({ ...campaigns, kinds: campaignKinds, pages: campaignPages }, [listTask, audienceList, readiness])
            : described({ ...fleet, kinds: fleetKinds, pages: [] }, [machines]),
    },
    // Home waits for the owner's settings, which answer when the test says.
    (body) =>
      body["action"] === "home" && body["intent"] === "present"
        ? (presented++, new Promise<undefined>(() => {}))
        : body["action"] !== "settings"
          ? Promise.resolve(undefined)
          : answered
            ? Promise.resolve(answered)
            : settings.call(),
  );
  const logout = heldLogout(p);
  try {
    await until("the person's apps in the shell", () => !!navLink(p.host, "Campaigns"));
    navLink(p.host, "Campaigns").click();
    await p.at("app");
    p.ports.clock.advance(PAUSE_MS);
    menuItem(p.host, "Sign out").click();
    await until("the logout call", () => logoutsOf(p) === 1);
    navLink(p.host, "Fleet").click();
    p.find("Audiences")!.click();
    for (let i = 0; i < 5; i++) await settled();
    same(heading(p.host), "Campaigns", "the screen after the presses");
    history.back();
    await until("Home, still waiting for the owner's settings", () => location.pathname === "/" && p.host.dataset.step === "loading");
    logout.answer(unreachable());
    await until("the failure is told", () => heading(p.host) === "Unable to sign out");
    answered = { revision: "position", instance: true, organization: true, reminder: true };
    settings.answer(answered);
    for (let i = 0; i < 10; i++) await settled();
    same(heading(p.host), "Unable to sign out", "the page once the owner's settings answered");
    same(location.pathname + location.search, "/", "the address");
    same(presented, 0, "reminders presented behind the failure");
    // The reminder waits for Home, which Back opens.
    await p.press("Back");
    await p.at("ownership");
    same([heading(p.host), presented], ["You hold both owner roles", 1], "the reminder, presented once Home is back");
    same(logoutsOf(p), 1, "logouts");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: a sign-out from an app's screen that succeeds shows the signed-out screen once, whatever Back opened meanwhile", async () => {
  const p = workspaceAt();
  const logout = heldLogout(p);
  try {
    await p.at("home");
    await p.press("Campaigns");
    await p.at("app");
    p.ports.clock.advance(PAUSE_MS);
    menuItem(p.host, "Sign out").click();
    await until("the logout call", () => logoutsOf(p) === 1);
    history.back();
    await p.at("home");
    logout.answer({ ok: true, value: null });
    await until("the signed-out screen", () => heading(p.host) === "You're signed out");
    for (let i = 0; i < 10; i++) await settled();
    same(heading(p.host), "You're signed out", "the screen once everything answered");
    same(p.reads.filter((r) => r === "identity/signed-out").length, 1, "the signed-out screen's reads");
    same(p.address.pathname, "/signed-out", "the address");
    ok(!p.host.querySelector('nav[aria-label="Apps"]'), "the shell drawn over the signed-out screen");
    ok(!p.host.hasAttribute("aria-busy"), "the signed-out screen says it is busy");
    same(logoutsOf(p), 1, "logouts");
  } finally {
    await p.stop();
  }
});

// The walks below change history about 40 times.
test("MI7 workspace: the sign-out walks below wait until the browser allows their history changes", () => allowance(40));

/** Fails unless the page says it is busy and each control that would act says it is disabled. */
function heldAll(p: ReturnType<typeof navigatorAt>, where: string) {
  same(p.host.getAttribute("aria-busy"), "true", where + ": the page busy");
  const held = acting(p.host);
  ok(held.length >= 8, `${where}: controls held: ${held.length}`);
  for (const c of held) same(c.getAttribute("aria-disabled"), "true", `${where}: ${c.textContent}`);
}
/** Home's view, as the signed-in part reads it each time it draws the workspace. */
const homeViews = (p: ReturnType<typeof navigatorAt>) =>
  p.api.calls.filter((c) => c === 'builtin interfaceViewRead(accountId: "self", screen: "os/home")').length;
/** Your look from the person's menu, then the browser's Back: the visit goes on from the screen headed where, in a workspace drawn anew. */
async function overLook(p: ReturnType<typeof navigatorAt>, where: string) {
  const looks = p.api.calls.filter((c) => c === 'builtin interfaceViewRead(accountId: "self", screen: "os/look")').length;
  menuItem(p.host, "Appearance").click();
  await until("Your look", () => p.address.pathname === "/look" && p.api.calls.filter((c) => c === 'builtin interfaceViewRead(accountId: "self", screen: "os/look")').length > looks);
  const views = homeViews(p);
  history.back();
  await until(where + " again", () => homeViews(p) > views && heading(p.host) === where);
}

test("MI7 workspace: when Back reaches Home in a visit resumed after Your look while a sign-out from an app's screen is out, the workspace drawn anew is held, sends one logout and shows the failure page", async () => {
  const p = workspaceAt();
  const logout = heldLogout(p);
  try {
    await p.at("home");
    await p.press("Campaigns");
    await p.at("app");
    await overLook(p, "Campaigns");
    p.ports.clock.advance(PAUSE_MS);
    menuItem(p.host, "Sign out").click();
    await until("the logout call", () => logoutsOf(p) === 1);
    await until("Campaigns held", () => p.host.getAttribute("aria-busy") === "true");
    heldAll(p, "Campaigns while the call is out");
    const views = homeViews(p);
    history.back();
    await p.at("home");
    same(homeViews(p), views + 1, "Home's view read again: the workspace is drawn anew");
    // Neither the menu's Sign out nor a place of the shell does anything.
    menuItem(p.host, "Sign out").click();
    navLink(p.host, "Fleet").click();
    for (let i = 0; i < 5; i++) await settled();
    same([heading(p.host), location.pathname, logoutsOf(p)], ["You're signed in", "/", 1], "Home after the presses");
    heldAll(p, "Home drawn anew while the call is out");
    logout.answer(unreachable());
    await until("the failure is told", () => heading(p.host) === "Unable to sign out");
    same(role(p.host, "lead")?.textContent, noticeText("os/home", "problem", "unreachable"), "the failure's words");
    for (let i = 0; i < 10; i++) await settled();
    same(heading(p.host), "Unable to sign out", "the page once everything answered");
    ok(!p.host.hasAttribute("aria-busy"), "the page still says it is busy");
    ok(acting(p.host).every((c) => c.getAttribute("aria-disabled") !== "true"), "a control still says it is disabled");
    // Still signed in: Back leads Home, and the person's apps open.
    await p.press("Back");
    await p.at("home");
    navLink(p.host, "Fleet").click();
    await until("Fleet opened", () => heading(p.host) === "Fleet");
    // Told once: a workspace drawn anew later tells it no more.
    await overLook(p, "Fleet");
    for (let i = 0; i < 10; i++) await settled();
    same([heading(p.host), p.host.getAttribute("aria-busy")], ["Fleet", null], "Fleet, drawn anew once the failure was told");
    same(logoutsOf(p), 1, "logouts");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: a failed sign-out that its own screen told is not told again by a workspace drawn anew later", async () => {
  const p = workspaceAt();
  p.ports.identity.logout = () => {
    p.ports.calls.push("identity.logout");
    return Promise.resolve(unreachable());
  };
  try {
    await p.at("home");
    await p.press("Campaigns");
    await p.at("app");
    p.ports.clock.advance(PAUSE_MS);
    menuItem(p.host, "Sign out").click();
    await until("the failure is told", () => heading(p.host) === "Unable to sign out");
    await p.press("Back");
    await p.at("home");
    await overLook(p, "You're signed in");
    for (let i = 0; i < 10; i++) await settled();
    same([heading(p.host), p.host.getAttribute("aria-busy")], ["You're signed in", null], "Home, drawn anew once the failure was told");
    same(logoutsOf(p), 1, "logouts");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: when Back reads a new access scope while a sign-out from an app's screen is out, the workspace drawn anew is held and shows the failure page", async () => {
  let scope = stamp;
  const p = workspaceAt(undefined, { myApps: () => directoryOf(scope) });
  const logout = heldLogout(p);
  try {
    await p.at("home");
    await p.press("Campaigns");
    await p.at("app");
    p.ports.clock.advance(PAUSE_MS);
    menuItem(p.host, "Sign out").click();
    await until("the logout call", () => logoutsOf(p) === 1);
    // Back reads the directory again, which now has another scope.
    scope = "b".repeat(64);
    const views = homeViews(p);
    history.back();
    await until("Home's view read again: the workspace is drawn anew", () => homeViews(p) === views + 1);
    await p.at("home");
    await until("the person's apps in the shell", () => !!navLink(p.host, "Fleet"));
    heldAll(p, "Home drawn anew while the call is out");
    logout.answer(unreachable());
    await until("the failure is told", () => heading(p.host) === "Unable to sign out");
    same(role(p.host, "lead")?.textContent, noticeText("os/home", "problem", "unreachable"), "the failure's words");
    for (let i = 0; i < 10; i++) await settled();
    same([heading(p.host), location.pathname], ["Unable to sign out", "/"], "the page once everything answered");
    ok(!p.host.hasAttribute("aria-busy"), "the page still says it is busy");
    same(logoutsOf(p), 1, "logouts");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: a sign-out from an app's screen that succeeds after the workspace was drawn anew shows the signed-out screen once", async () => {
  const p = workspaceAt();
  const logout = heldLogout(p);
  try {
    await p.at("home");
    await p.press("Campaigns");
    await p.at("app");
    await overLook(p, "Campaigns");
    p.ports.clock.advance(PAUSE_MS);
    menuItem(p.host, "Sign out").click();
    await until("the logout call", () => logoutsOf(p) === 1);
    const views = homeViews(p);
    history.back();
    await p.at("home");
    same(homeViews(p), views + 1, "Home's view read again: the workspace is drawn anew");
    logout.answer({ ok: true, value: null });
    await until("the signed-out screen", () => heading(p.host) === "You're signed out");
    for (let i = 0; i < 10; i++) await settled();
    same(heading(p.host), "You're signed out", "the screen once everything answered");
    same(p.reads.filter((r) => r === "identity/signed-out").length, 1, "the signed-out screen's reads");
    same(p.address.pathname, "/signed-out", "the address");
    ok(!p.host.querySelector('nav[aria-label="Apps"]'), "the shell drawn over the signed-out screen");
    ok(!p.host.hasAttribute("aria-busy"), "the signed-out screen says it is busy");
    same(logoutsOf(p), 1, "logouts");
  } finally {
    await p.stop();
  }
});

test("MI7 workspace: an owner's reminder that comes with a late directory waits while Home tells a failed sign-out, and opens once after Try again", async () => {
  const directory = later<ApiOutcome>();
  const listed = catalogue([{ ...campaigns, kinds: names(campaignKinds), pages: names(campaignPages) }, identity]);
  let first = true;
  let presented = 0;
  const p = navigatorAt(
    {
      // The first directory read answers when the test says.
      myApps: () => (first ? ((first = false), directory.call()) : listed),
      interfaceAppForMe: (args) =>
        args.app === "identity"
          ? described(identity, identity.tasks)
          : described({ ...campaigns, kinds: campaignKinds, pages: campaignPages }, [listTask, audienceList, readiness]),
    },
    // The owner's settings say a reminder is due; the reminder, once presented, stays on the page.
    (body) =>
      body["action"] === "home" && body["intent"] === "present"
        ? (presented++, new Promise<undefined>(() => {}))
        : body["action"] !== "settings"
          ? Promise.resolve(undefined)
          : Promise.resolve({ revision: "position", instance: true, organization: true, reminder: true } as Reply),
  );
  const logout = heldLogout(p);
  try {
    await p.at("home");
    for (let i = 0; i < 5; i++) await settled();
    same([p.host.dataset.step, p.api.calls.filter((c) => c.includes("myApps")).length], ["home", 1], "Home loaded, its directory still out");
    p.ports.clock.advance(PAUSE_MS);
    menuItem(p.host, "Sign out").click();
    await until("the logout call", () => logoutsOf(p) === 1);
    logout.answer(unreachable());
    await until("Home tells the failure", () => p.host.dataset.step === "problem");
    const told = role(p.host, "notices")?.textContent;
    same(told, noticeText("os/home", "problem", "unreachable"), "the failure's words");
    directory.answer(listed);
    for (let i = 0; i < 10; i++) await settled();
    same(
      [p.host.dataset.step, role(p.host, "notices")?.textContent, location.pathname, presented],
      ["problem", told, "/", 0],
      "Home once the directory answered",
    );
    // Try again: Home loads anew, and the reminder opens, once.
    p.ports.clock.advance(PAUSE_MS);
    await p.press("Try again");
    await p.at("ownership");
    for (let i = 0; i < 10; i++) await settled();
    same([heading(p.host), presented], ["You hold both owner roles", 1], "the reminder after Try again");
    same(logoutsOf(p), 1, "logouts");
  } finally {
    await p.stop();
  }
});
