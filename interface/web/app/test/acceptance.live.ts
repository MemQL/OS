// Run inside an exact CSS viewport against the disposable local nodes.
// Faults drop one real read or its reply, without changing the machine's network.
// First a record's screen is reloaded at its address, then the walk runs
// from Home; no address or history entry may hold what the walk types, nor
// a token: the page's own session's, checked here, or the session's token
// the runner alone holds, which it checks in what each document reports.
import "../src/page.css";
import { startSignedIn } from "../src/signedin";
import { httpApi } from "../src/http/api";
import { systemClock } from "../src/http/clock";
import { plain } from "../src/draw/plain/plain";
import { fakeApi, fakePorts, rows, SESSION } from "./fakes";

const host = document.getElementById("app")!;
// The frame names the width. A reload at a screen's address keeps it for
// this tab, and says where the reload was.
const frame = new URLSearchParams(location.search).get("frame") ?? sessionStorage.getItem("frame") ?? "";
sessionStorage.setItem("frame", frame);
const phone = frame === "phone";
const reloaded = sessionStorage.getItem("reloaded");
sessionStorage.removeItem("reloaded");
// Every address and history entry written here, in this document.
const written: string[] = [];
for (const name of ["pushState", "replaceState"] as const) {
  const change = history[name];
  history[name] = function (this: History, state: unknown, unused: string, url?: string | URL | null) {
    written.push(String(url ?? "") + " " + JSON.stringify(state));
    change.call(this, state, unused, url);
  };
}
// A record's name or a value the walk types, an email address or a token.
const typed = /Audience \d|Item \d|absent|unsent|Local draft|Fresh|Updated|Revoked|@|Bearer/;
const decoded = (w: string) => {
  try {
    return decodeURIComponent(w);
  } catch {
    return w;
  }
};
// What this document wrote, and the address and history entry it is at.
const entries = () => written.concat(location.href, JSON.stringify(history.state));
const marked = (w: string) => typed.test(w) || w.includes(SESSION.accessToken);
const unmarked = () => !entries().some((w) => marked(w) || marked(decoded(w)));
// The runner checks each entry, as written and decoded, for the token it holds.
const report = () =>
  fetch("/written", { method: "POST", body: JSON.stringify(entries().flatMap((w) => [w, decoded(w)])) });
const here = () => location.pathname + location.search;
const record = "/apps/campaigns/audience/row150?account=self";
// The audiences' own screen, their list, and the page of the app's delivery check.
const kind = "/apps/campaigns/audience?account=self";
const delivery = "/apps/campaigns/delivery?account=self";
const place = {
  get pathname() {
    return location.pathname;
  },
  get search() {
    return location.search;
  },
  hash: "",
  replace(path: string) {
    history.replaceState(null, "", path);
  },
};
let phase = "open",
  failRead = false,
  revokeOnRead = false,
  loseSave = false,
  saves = 0,
  reads = 0;
function cut(input: RequestInfo | URL, init: RequestInit | undefined, point: string) {
  const headers = new Headers(init?.headers);
  headers.set("X-Test-Interrupt", point);
  return fetch(input, { ...init, headers });
}
const port = httpApi(
  "",
  () => undefined,
  async () => ({ ok: false, failure: { kind: "unreachable" } }),
  {
    fetch: async (input, init) => {
      const text = JSON.parse(String(init?.body)).query as string;
      if (text.startsWith("query audiences(")) {
        reads++;
        if (revokeOnRead) {
          revokeOnRead = false;
          const reply = await fetch(input, init);
          await reply.clone().text();
          if (!(await fetch("/revoke", { method: "POST" })).ok) throw Error();
          return reply;
        }
        if (failRead) {
          failRead = false;
          return cut(input, init, "read");
        }
      }
      if (text.startsWith("builtin campaignSaveAudience(")) {
        saves++;
        if (loseSave) {
          loseSave = false;
          return cut(input, init, "response");
        }
      }
      return fetch(input, init);
    },
  },
);
const other = httpApi(
  "",
  () => undefined,
  async () => ({ ok: false, failure: { kind: "unreachable" } }),
);
const pause = () => new Promise((resolve) => setTimeout(resolve, 16));
const check = (stage: string, ok: unknown) => {
  if (!ok) {
    phase = stage;
    throw Error();
  }
};
async function wait(stage: string, ready: () => boolean) {
  phase = stage;
  const until = performance.now() + 9000;
  while (!ready()) {
    if (performance.now() > until) throw Error();
    await pause();
  }
}
const at = (step: string) => wait(step, () => host.dataset.step === step);
const find = (name: string) =>
  [...host.querySelectorAll("button")].find(
    (b) => !b.disabled && (b.getAttribute("aria-label")?.endsWith(": " + name) || b.textContent === name),
  );
const field = (name: string) => host.querySelector<HTMLInputElement>('input[name="' + name + '"]')!;
function layout() {
  check(
    "layout",
    innerWidth === (phone ? 390 : 1160) && innerHeight === 844 && document.documentElement.scrollWidth <= innerWidth,
  );
  for (const button of host.querySelectorAll("button")) {
    const box = button.getBoundingClientRect();
    check("layout", box.left >= -1 && box.right <= innerWidth + 1);
  }
}
async function press(name: string, stage = name) {
  await wait(stage, () => !!find(name));
  const button = find(name)!;
  button.scrollIntoView({ block: "center" });
  button.focus();
  button.click();
}
// The records listed: the kind's other tasks, below them, open no record.
const labels = () =>
  [...host.querySelectorAll("li[data-item] button")]
    .map((b) => b.getAttribute("aria-label") ?? "")
    .filter((label) => label.startsWith("Open: "))
    .map((label) => label.slice("Open: ".length));
async function move(name: string, stage: string) {
  const previous = host.querySelector('input[name="filter"]');
  await press(name, stage);
  await wait(stage, () => host.dataset.step === "records" && field("filter") !== previous);
  layout();
}
async function search(value: string) {
  field("filter").value = value;
  await move("Filter", "search");
}
const ports = {
  api: () => port,
  way: plain,
  clock: systemClock,
  ownHost: location.hostname,
  identity: fakePorts().identity,
  leave: () => {},
};
// A record's screen has an address of its own: reload it there.
async function address() {
  const page = startSignedIn(host, place, SESSION, () => {}, ports);
  try {
    await press("Campaigns", "address");
    await press("Audiences", "address");
    await press("Audience 150", "address");
    await wait("address", () => host.dataset.step === "record" && here() === record);
  } finally {
    page.stop();
  }
  check("typed values", unmarked());
  await report();
  sessionStorage.setItem("reloaded", record);
  location.reload();
  // The reload ends this document before the wait does.
  await new Promise((resolve) => setTimeout(resolve, 9000));
  check("reload", false);
}
// After the reload the same record's screen is read again from the node,
// and Back leads up from it, screen by screen, to Home.
async function landed() {
  check("reload", reloaded === record && here() === record);
  const page = startSignedIn(host, place, SESSION, () => {}, ports);
  try {
    await wait("reload", () => host.dataset.step === "record" && !!find("Edit"));
    layout();
    // The shell is drawn around it, and the kind's read names the record: its
    // heading, its tab's title and the last of its crumbs, below links to
    // Home, the app and the kind.
    const crumbs = [...host.querySelectorAll('nav[aria-label="Breadcrumb"] li')];
    check(
      "reload",
      !!host.querySelector("header") &&
        !!host.querySelector('nav[aria-label="Apps"]') &&
        host.querySelector('[data-role="title"]')?.textContent === "Audience 150" &&
        document.title.startsWith("Audience 150 · ") &&
        crumbs.map((c) => c.textContent).join("/") === "Home/Campaigns/Audiences/Audience 150" &&
        crumbs.slice(0, -1).every((c) => !!c.querySelector("a[href]")) &&
        !!crumbs.at(-1)?.querySelector('[aria-current="page"]'),
    );
    await press("Edit", "reload");
    await wait("reload", () => host.dataset.step === "edit");
    check(
      "reload",
      field("name").value === "Audience 150" &&
        here() === "/apps/campaigns/audience/row150/campaignSaveAudience.edit?account=self",
    );
    await press("Cancel", "reload");
    await wait("reload", () => host.dataset.step === "record" && here() === record);
    await press("Back", "parent");
    await wait("parent", () => host.dataset.step === "records" && here() === kind);
    check(
      "parent",
      labels()[0] === "Audience 150" &&
        !find("Previous") &&
        !!find("Create") &&
        host.querySelector('[data-role="title"]')?.textContent === "Audiences",
    );
    await press("Back", "parent");
    await wait("parent", () => !!find("Audiences") && !!find("Delivery") && here() === "/apps/campaigns?account=self");
    await press("Back", "parent");
    await wait("parent", () => host.dataset.step === "home" && here() === "/");
  } finally {
    page.stop();
  }
  // A kind's list and a page each open at their own address, as in a new tab.
  for (const [stage, address, ready] of [
    ["kind address", kind, () => host.dataset.step === "records" && labels()[0] === "Audience 150" && !!find("Create")],
    ["page address", delivery, () => host.dataset.step === "actions" && !!find("Check") && !find("Audience 150")],
  ] as const) {
    history.replaceState(null, "", address);
    const opened = startSignedIn(host, place, SESSION, () => {}, ports);
    try {
      await wait(stage, () => ready() && here() === address);
      layout();
    } finally {
      opened.stop();
    }
  }
  history.replaceState(null, "", "/");
}
async function verify() {
  const page = startSignedIn(host, { pathname: "/", hash: "", replace: () => {} }, SESSION, () => {}, ports);
  try {
    await press("Campaigns");
    await press("Audiences");
    await at("records");
    layout();
    check("first", labels().length === 8 && labels()[0] === "Audience 150" && !find("Previous"));
    const pages: string[][] = [];
    const all = new Set<string>();
    for (;;) {
      const names = labels();
      check("forward", names.length > 0 && names.length <= 8 && pages.length < 30);
      pages.push(names);
      for (const name of names) {
        check("duplicates", !all.has(name));
        check("page order", name === "Audience " + String(150 - all.size).padStart(3, "0"));
        all.add(name);
      }
      if (!find("Next")) break;
      await move("Next", "forward");
    }
    check("last", all.size === 150 && !!find("Audience 001"));
    await press("Audience 001", "selected");
    await at("record");
    history.back();
    await at("records");
    check("selected", document.activeElement === find("Audience 001"));
    check(
      "history",
      !JSON.stringify(history.state).match(/Audience|row001|cursor|account/i) && !location.href.includes("row001"),
    );
    for (const expected of pages.slice(0, -1).reverse()) {
      await move("Previous", "reverse");
      check("reverse", labels().join() === expected.join());
    }
    check("reverse", !find("Previous"));
    // Observe a change on a later provider page without refreshing it by hand.
    for (let i = 0; i < pages.length - 1; i++) await move("Next", "event");
    check("event", !!find("Audience 002"));
    const target = await other.call("appForMe", { app: "campaigns", recordType: "audience", recordId: "row002" });
    const app =
      target.kind === "rows"
        ? (target.rows[0]?.app as { tasks: { id: string; inputs: { name: string; value?: string }[] }[] })
        : undefined;
    const version = app?.tasks
      .find((t) => t.id === "campaignSaveAudience.edit")
      ?.inputs.find((i) => i.name === "expectedVersion")?.value;
    check("event", !!version);
    const change = await other.call("campaignSaveAudience", {
      accountId: "self",
      audienceId: "row002",
      name: "Second changed",
      confirmation: "required",
      status: "active",
      expectedVersion: version!,
    });
    check("event", change.kind === "rows");
    await wait("event", () => !find("Audience 002") && !!find("Audience 001"));

    await search("Audience 001");
    check("search", labels().join() === "Audience 001" && !find("Next") && !find("Previous"));
    await search("absent");
    check("search", !labels().length && !!host.textContent?.includes("No matching"));
    await search("");
    failRead = true;
    await press("Refresh", "stale");
    await wait("stale", () => !!host.textContent?.includes("out of date"));
    await wait("retry", () => !host.textContent?.includes("out of date") && !!find("Audience 150"));
    const count = reads;
    field("filter").value = "unsent";
    field("filter").focus();
    window.dispatchEvent(new Event("offline"));
    await wait("offline", () => !!host.textContent?.includes("offline"));
    const saved = await other.call("campaignSaveAudience", {
      accountId: "self",
      audienceId: "fresh",
      name: "Fresh audience",
      confirmation: "required",
      status: "active",
      expectedVersion: "new",
    });
    check("offline", saved.kind === "rows" && reads === count && !find("Fresh audience"));
    window.dispatchEvent(new Event("online"));
    await wait("resume", () => !!find("Fresh audience"));
    check("resume", field("filter").value === "unsent" && document.activeElement === field("filter"));
    await search("Audience 001");
    await press("Audience 001", "fourth");
    await at("record");
    layout();
    await press("Edit");
    await at("edit");
    layout();
    field("name").value = "Local draft";
    field("name").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    await at("review");
    layout();
    window.dispatchEvent(new Event("offline"));
    await press("Confirm");
    await at("recovery");
    window.dispatchEvent(new Event("online"));
    await press("Back");
    await at("edit");
    check("keyboard", field("name").value === "Local draft" && saves === 0);
    await press("Cancel");
    await at("record");
    await press("Edit");
    await at("edit");
    check("discard", field("name").value === "Audience 001");
    await press("Cancel");
    await at("record");
    await press("Back");
    await at("records");
    await search("Fresh audience");
    await press("Fresh audience", "save result");
    await at("record");
    await press("Edit");
    await at("edit");
    field("name").value = "Updated audience";
    await press("Review");
    await at("review");
    loseSave = true;
    await press("Confirm");
    await at("recovery");
    window.dispatchEvent(new Event("online"));
    await press("Check result", "save result");
    await at("record");
    check("save result", saves === 1 && host.textContent?.includes("Updated audience"));
    await press("Back");
    await at("records");
    await search("Audience 001");
    await press("Audience 001", "permission");
    await at("record");
    await press("Edit");
    await at("edit");
    field("name").value = "Revoked edit";
    await press("Review");
    await at("review");
    check("permission", (await fetch("/revoke", { method: "POST" })).ok);
    await press("Confirm");
    await wait("after revoke", () => host.dataset.step === "home");
    check("scope", saves === 1 && !host.textContent?.includes("Revoked edit"));
    // Re-enter as a reader. Hold the next authorized list reply while
    // membership is removed. It must never paint over the new scope.
    await press("Campaigns");
    await press("Audiences");
    await at("records");
    check("permission", !!find("Updated audience"));
    revokeOnRead = true;
    await press("Refresh", "late");
    // A membership removal revokes the session. With renewal unavailable
    // Home must clear the directory and offer recovery, not keep stale rows.
    await wait("late", () => host.dataset.step === "problem");
    check("late", !host.querySelector("li[data-item]") && !find("Campaigns"));
    check("scope", !find("Updated audience") && !host.textContent?.includes("Revoked edit") && saves === 1);
  } finally {
    page.stop();
  }
  await remainingPickers();
  check("typed values", unmarked());
  phase = "pass";
}
void (reloaded === null ? address() : landed().then(verify).then(report))
  .catch(() => {})
  .then(() => fetch("/proof", { method: "POST", body: phase }));

// Cover the remaining adapters in both viewports using their reviewed
// response shapes. Only the audience proof above uses live application data.
async function remainingPickers() {
  const sample = Array.from({ length: 103 }, (_, i) => ({
    id: "item" + i,
    name: "Item " + String(i + 1).padStart(3, "0"),
    privateField: "never render this",
  }));
  const batch = (after?: string) => {
    const start = after === undefined ? 0 : Number(after.slice(4));
    const end = start + 50;
    return { records: sample.slice(start, end), next: end < sample.length ? "page" + end : undefined };
  };
  for (const [id, operation, kind] of [
    ["campaigns", "templatesForAccount", "template"],
    ["campaigns", "journeys", "journey"],
    ["campaigns", "senderIdentitiesForAccount", "sender"],
    ["deployables", "deployableInventory", "website"],
    ["fleet", "fleetMachines", "machine"],
    ["branding", "brandKitList", "kit"],
  ] as const) {
    const app = { id, name: "Tools", purpose: "Browse the collection." };
    const task = {
      id: operation + ".list",
      subject: "item",
      intent: "list",
      operation,
      channel: id === "campaigns" ? "query" : "builtin",
      effect: "List items.",
    };
    const meta = { version: 1, scope: "a".repeat(64), revision: "b".repeat(64) };
    const api = fakeApi({
      myApps: rows({ ...meta, apps: [app] }),
      // The kind whose list this is, as the app declares it.
      appForMe: rows({ ...meta, app: { ...app, tasks: [task], kinds: [{ id: kind, name: "item", plural: "items", list: task.id }] } }),
      myAccounts: rows({
        accounts: [{ accountId: "self", name: "Example", role: "owner", primary: true }],
        sessionAccountId: "self",
      }),
      currentUser: rows({ displayName: "Reviewer" }),
      deployableInventory: (args) => {
        const page = batch(args.after as string | undefined);
        return rows({ records: page.records.map((r) => ({ ...r, label: r.name })), next: page.next });
      },
      brandKitList: rows(...sample.map((r) => ({ ...r, kitId: r.id }))),
      fleetMachines: rows({ machines: sample.map(({ name, id }) => ({ name, agent: { ID: id } })) }),
    });
    const query = api.query;
    api.query = async (name, args, signal, cursor) => {
      if (name !== operation) return query(name, args, signal, cursor);
      if (name === "senderIdentitiesForAccount") return rows(...sample.map((r) => ({ ...r, fromName: r.name })));
      const page = batch(cursor);
      return { kind: "rows", rows: page.records, cursor: page.next };
    };
    // Home lists Deployables once, by its page of its own: its workspace
    // screen opens at its address.
    const own = id === "deployables";
    const start = { pathname: own ? "/apps/" + id : "/", search: own ? "?account=self" : "", hash: "", replace: () => {} };
    const page = startSignedIn(host, start, SESSION, () => {}, {
      api: () => api,
      way: plain,
      clock: systemClock,
      ownHost: location.hostname,
      identity: fakePorts().identity,
      leave: () => {},
    });
    try {
      if (!own) await press("Tools", "load");
      await press("Items", "load");
      await at("records");
      let n = 0;
      for (;;) {
        layout();
        check("page order", !host.textContent?.includes("never render this"));
        const list = labels();
        check("page order", !!list.length && list.length <= 8);
        for (const label of list) {
          check("page order", label === sample[n++]?.name);
        }
        if (!find("Next")) break;
        await move("Next", "forward");
      }
      check("last", n === sample.length);
      await move("Previous", "reverse");
      check(
        "reverse",
        labels().at(-1) ===
          (id === "branding" || id === "fleet" || operation === "senderIdentitiesForAccount" ? "Item 096" : "Item 100"),
      );
      await search("Item 001");
      check("search", labels().join() === "Item 001" && !find("Next") && !find("Previous"));
      await search("Item 103");
      check("search", labels().join() === "Item 103" && !find("Next") && !find("Previous"));
    } finally {
      page.stop();
    }
  }
}
