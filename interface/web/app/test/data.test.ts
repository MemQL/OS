import { test, ok, same } from "./harness";
import { DataManager, type Selection } from "../src/flow/data";

import { fakeApi, rows, settled } from "./fakes";
import { httpApi } from "../src/http/api";
import { navigatorAt, catalogue, campaigns, described, listTask, until, formSite } from "./signedin.test";

const list: Selection = {
  app: "sample",
  operation: "things",
  channel: "query",
  projection: "labels/v1",
  revision: "one",
  args: { accountId: "here", after: "next" },
};
const page = { choices: [{ key: "a", label: "A", target: { app: "sample" } }] };

test("MI3 data shares only identical scoped projections, expires and refreshes", async () => {
  let now = 0,
    calls = 0;
  const cache = new DataManager("session", () => now);
  const second = new DataManager("different", () => now);
  const load = async () => {
    calls++;
    return page;
  };
  const sameList = { ...list, args: { after: "next", accountId: "here" } };
  await Promise.all([cache.read(list, load), cache.read(sameList, load)]);
  await cache.read(list, load);
  same(calls, 1, "one in-flight read and one cached page");
  await second.read(list, load);
  for (const extra of [
    { app: "new" },
    { revision: "new" },
    { operation: "new" },
    { channel: "builtin" },
    { projection: "other" },
    ...["accountId", "after", "filter", "order"].map((k) => ({ args: { ...list.args, [k]: "new" } })),
  ]) {
    await cache.read({ ...list, ...extra }, load);
  }
  same(calls, 11, "no scope, operation, projection, revision or argument collision");
  await cache.read(list, load, true);
  now += 60000;
  await cache.read(list, load);
  same(calls, 13, "explicit and expired reads");
  cache.invalidate("other");
  await cache.read(list, load);
  same(calls, 13, "unrelated app retained");
  cache.invalidate("sample");
  await cache.read(list, load);
  same(calls, 14, "affected app invalidated");
  cache.close();
  second.close();
});

test("MI3 data cancels retired reads and rejects late arrivals and errors", async () => {
  const cache = new DataManager("here");
  let release!: () => void, signal!: AbortSignal;
  const slow = cache
    .read(list, (s) => {
      signal = s;
      return new Promise((resolve) => {
        release = () => resolve(page);
      });
    })
    .then(
      () => false,
      () => true,
    );
  await Promise.resolve();
  await cache.read(list, async () => ({ choices: [] }), true);
  ok(signal.aborted, "refresh stops obsolete transport");
  release();
  ok(await slow, "late response retired");
  same(await cache.read(list, async () => page), { choices: [] }, "empty is a valid result");
  await cache
    .read(
      list,
      async () => {
        throw Error();
      },
      true,
    )
    .catch(() => {});
  same(await cache.read(list, async () => page), page, "failed refresh is never cached");
  cache.close();
  ok(
    await cache
      .read(list, async () => page)
      .then(
        () => false,
        () => true,
      ),
    "session closed",
  );
});

const pause = (ms: number) => new Promise((resolve) => window.setTimeout(resolve, ms));
const scope = "a".repeat(64);
const version = "b".repeat(64);

test("MI3 data closes a wait, rejects late notifications and shares one refresh after a burst", async () => {
  const api = fakeApi();
  const data = new DataManager(scope);
  const reads: boolean[] = [];
  const complete: ((revision: string) => void)[] = [];
  const signals: AbortSignal[] = [];
  api.changes = async (operation, bound, after, signal) => {
    if (!after) return rows({ scope, revision: version });
    signals.push(signal);
    return new Promise((resolve) => complete.push((revision) => resolve(rows({ scope, revision }))));
  };
  try {
    data.observe(
      {
        api,
        app: list.app,
        operation: list.operation,
        status() {},
        async load(fresh) {
          reads.push(fresh);
        },
      },
      true,
    );
    await pause(370);
    same(reads, [true], "one initial read");
    complete[0]!(version);
    await pause(380);
    same(reads, [true], "no duplicate on unchanged heartbeat");
    complete[1]!("c".repeat(64));
    await pause(360);
    same(reads, [true, true], "new revision");
    data.invalidate(list.app);
    data.invalidate(list.app);
    await settled();
    ok(signals[2]!.aborted, "watch retired by mutation");
    complete[2]!("d".repeat(64));
    await settled();
    same(reads, [true, true, true], "one replacement and ignored late result");
    data.leave();
    data.invalidate(list.app);
    await settled();
    same(reads.length, 3, "inactive list");
  } finally {
    data.close();
  }
});

test("MI3 data retries an interrupted stream and refreshes after missed changes", async () => {
  const api = fakeApi();
  const data = new DataManager(scope);
  const states: (string | undefined)[] = [];
  let reads = 0,
    waiting = false;
  api.changes = async (op, bound, after) => {
    if (after && !waiting) {
      waiting = true;
      return { kind: "unreachable" };
    }
    return rows({ scope, revision: version });
  };
  try {
    data.observe(
      {
        api,
        app: list.app,
        operation: list.operation,
        status: (id) => states.push(id),
        async load() {
          reads++;
        },
      },
      true,
    );
    await pause(450);
    same(states, [undefined, "stale"], "marked interrupted");
    await pause(1100);
    same(states.at(-1), undefined, "reconnected");
    same(reads, 3, "initial, recheck on failure, reconnect sync");
  } finally {
    data.close();
  }
});

test("MI3 data cancels HTTP reads and waits without refreshing a retired session", async () => {
  let sent = 0,
    renew = 0;
  const port = httpApi(
    "",
    () => undefined,
    async () => {
      renew++;
      return { ok: false, failure: { kind: "unreachable" } };
    },
    {
      fetch: async (_, options) => {
        sent++;
        return new Promise((resolve) =>
          options?.signal?.addEventListener("abort", () => resolve(new Response("", { status: 401 }))),
        );
      },
    },
  );
  for (const operation of [
    (s: AbortSignal) => port.query("audiences", {}, s),
    (s: AbortSignal) => port.changes!("audiences", scope, version, s),
  ]) {
    const controller = new AbortController();
    const result = operation(controller.signal);
    controller.abort();
    same((await result).kind, "unreachable", "aborted");
  }
  same(sent, 2, "two reads");
  same(renew, 0, "no renewal or replay");
});

test("MI3 data pauses a hidden list and reconciles before listening again", async () => {
  const data = new DataManager(scope);
  const api = fakeApi();
  let count = 0;
  let pending: AbortSignal | undefined;
  api.changes = async (_, bound, after, signal) => {
    if (!after) return rows({ scope, revision: version });
    pending = signal;
    return new Promise((resolve) => signal.addEventListener("abort", () => resolve({ kind: "unreachable" })));
  };
  try {
    data.observe(
      {
        api,
        app: list.app,
        operation: list.operation,
        status() {},
        async load() {
          count++;
        },
      },
      true,
    );
    await pause(400);
    Object.defineProperty(document, "hidden", { value: true, configurable: true });
    document.dispatchEvent(new Event("visibilitychange"));
    ok(pending?.aborted, "still listening");
    data.invalidate(list.app);
    await settled();
    same(count, 1, "hidden request");
    Reflect.deleteProperty(document, "hidden");
    document.dispatchEvent(new Event("visibilitychange"));
    await settled();
    same(count, 2, "foreground reconciliation");
  } finally {
    Reflect.deleteProperty(document, "hidden");
    data.close();
  }
});

test("MI3 data evicts old pages and bounds retained cursor history", async () => {
  const data = new DataManager(scope);
  let count = 0;
  try {
    for (let i = 0; i <= 17; i++)
      await data.read({ ...list, args: { after: String(i % 17) } }, async () => {
        count++;
        return page;
      });
    same(count, 18, "oldest page released");
  } finally {
    data.close();
  }
});

test("MI3 data reuses a projection for local filters, refreshes explicitly and reconciles on reconnect", async () => {
  let n = 0;
  const p = navigatorAt({
    myApps: catalogue([campaigns]),
    appForMe: described(campaigns, [listTask]),
    templatesForAccount: () => rows({ id: "one", name: "Letter " + ++n }),
  });
  try {
    await p.press("Campaigns");
    await p.press("Templates");
    await p.at("records");
    const filter = () => p.host.querySelector<HTMLInputElement>('input[name="filter"]')!;
    filter().value = "Letter";
    await p.press("Filter");
    await settled();
    same(n, 1, "same projection");
    await p.press("Refresh");
    await until("new list", () => !!p.find("Letter 2"));
    filter().value = "unfinished";
    filter().focus();
    window.dispatchEvent(new Event("offline"));
    await until("offline", () => !!p.host.textContent?.toLowerCase().includes("offline"));
    same(n, 2, "no offline background requests");
    window.dispatchEvent(new Event("online"));
    await until("resumed", () => !!p.find("Letter 3"));
    same(filter().value, "unfinished", "typed filter");
    same(document.activeElement, filter(), "focus");
    await p.press("Back");
    await p.at("app");
    window.dispatchEvent(new Event("online"));
    await settled();
    same(n, 3, "released listener");
  } finally {
    window.dispatchEvent(new Event("online"));
    await p.stop();
  }
});

test("MI3 data never sends or queues an offline confirmation", async () => {
  const p = formSite();
  try {
    await p.enter();
    await p.at("edit");
    p.field("name").value = "Local change";
    await p.press("Review");
    await p.at("review");
    window.dispatchEvent(new Event("offline"));
    await p.press("Confirm");
    await settled();
    same(p.saved.length, 0, "offline write");
    await p.at("recovery");
    window.dispatchEvent(new Event("online"));
    await settled();
    same(p.saved.length, 0, "reconnect replayed a write");
    await p.press("Back");
    await p.at("edit");
    same(p.field("name").value, "Local change", "draft retained");
  } finally {
    window.dispatchEvent(new Event("online"));
    await p.stop();
  }
});

test("MI3 data drops a previously shown list on a denied refresh", async () => {
  let allowed = true;
  const page = navigatorAt({
    myApps: catalogue([campaigns]),
    appForMe: described(campaigns, [listTask]),
    templatesForAccount: () =>
      allowed ? rows({ id: "one", name: "Old data" }) : { kind: "refused", code: "PermissionDenied", reference: "" },
  });
  try {
    await page.press("Campaigns");
    await page.press("Templates");
    await page.at("records");
    allowed = false;
    await page.press("Refresh");
    await page.at("forbidden");
    ok(!page.host.textContent?.includes("Old data"), "denied page retained records");
  } finally {
    await page.stop();
  }
});

test("MI3 cursor shows continuous row positions and can reach the exact last screen", async () => {
  const app = { id: "deployables", name: "Sites", purpose: "Manage sites." };
  const list = {
    ...listTask,
    id: "deployableInventory.list",
    operation: "deployableInventory",
    channel: "builtin",
    subject: "website",
    effect: "List websites.",
  };
  const fixtures = Array.from({ length: 19 }, (_, i) => ({ id: "site" + i, label: "Website " + i }));
  // Home lists this app once, by its page of its own: its screen in the
  // workspace opens from its address.
  const page = navigatorAt(
    {
      myApps: catalogue([app]),
      appForMe: described(app, [list]),
      deployableInventory: (args) =>
        args.after ? rows({ records: fixtures.slice(10) }) : rows({ records: fixtures.slice(0, 10), next: "second" }),
    },
    undefined,
    "/apps/deployables?account=self",
  );
  try {
    await page.at("app");
    await page.press("Websites");
    await page.at("records");
    for (const [action, range] of [
      ["Next", "9–10"],
      ["Next", "11–18"],
      ["Next", "19–19 of 19"],
      ["Previous", "11–18"],
      ["Previous", "9–10"],
    ] as const) {
      await page.press(action);
      await page.at("records");
      ok(page.host.textContent?.includes(range), "lost position " + range);
    }
  } finally {
    await page.stop();
  }
});
