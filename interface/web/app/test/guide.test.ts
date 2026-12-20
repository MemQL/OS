// Exercise the guide with the same signed-in harness and real browser
// history as other generated steps.
import { test, ok, same } from "./harness";
import { later, rows, settled, type ApiAnswer } from "./fakes";
import { navigatorAt, catalogue, campaigns, stamp, listTask, until } from "./signedin.test";

function guideFixture(result: ApiAnswer, enabled = true) {
  let revision = stamp;
  const tasks = [listTask, { ...listTask, id: "audiences.list", subject: "audience", operation: "audiences" }];
  const page = navigatorAt({
    myApps: catalogue([campaigns]),
    appForMe: () =>
      rows({
        version: 1,
        scope: stamp,
        revision,
        app: { ...campaigns, tasks, workflows: [{ id: "campaigns.links", title: "Private links" }] },
        guide: enabled
          ? { revision, goals: ["explore"], candidates: { explore: ["template", "audience"] } }
          : undefined,
      }),
    interfaceGuide: result,
  });
  const order = () =>
    [...page.host.querySelectorAll("li[data-item]")].map((row) => row.textContent!.split("1 action")[0]);
  return {
    ...page,
    order,
    change: () => {
      revision = "c".repeat(64);
    },
  };
}
const guideReply: ApiAnswer = (args) =>
  args.action === "ask"
    ? rows({ state: "waiting", ticket: "123456" })
    : rows({ state: "suggested", subject: "audience" });

for (const width of [390, 1160])
  test("MI6 guide compares and reverses the same groups at " + width, async () => {
    const p = guideFixture(guideReply);
    try {
      p.host.style.width = width + "px";
      await p.press("Campaigns");
      await p.at("app");
      const base = p.order();
      const appearance = () => [p.host.dataset.density, p.host.dataset.mode];
      const chosen = appearance();
      same(base[0], "Template", "default first");
      ok(!p.api.calls.some((x) => x.includes("interfaceGuide")), "no silent inference");
      await p.press("Compare layouts");
      await p.press("Explore the app");
      await until("proposal", () => !!p.find("Use for this visit"));
      const content = p.host.textContent!;
      ok(
        content.includes("Current order") && content.includes("Suggested order") && content.includes("Audience"),
        "compare",
      );
      ok(p.host.scrollWidth <= p.host.clientWidth + 1, "layout overflow");
      await p.press("Keep current layout");
      await p.at("app");
      same(p.order(), base, "unchanged after rejection");
      await p.press("Compare layouts");
      await p.press("Explore the app");
      await p.press("Use for this visit");
      await p.at("app");
      same(p.order(), [base[1], base[0], base[2]], "groups moved intact and private entry pinned");
      same(appearance(), chosen, "saved visual preferences");
      await p.press("Audience");
      await p.at("actions");
      await p.press("Back");
      await p.at("app");
      same(p.order()[0], base[1], "return without inference");
      await p.press("Restore original order");
      await until("restored", () => p.order()[0] === base[0]);
      same(p.order(), base, "restored");
      same(
        p.api.calls.filter((c) => c.includes("interfaceGuide") && c.includes('action: "ask"')).length,
        2,
        "only requested calls",
      );
      ok(
        !p.api.calls.some((c) => /interfaceLookSet|mutation |campaignSave|interfaceOwnChoiceSet/.test(c)),
        "no task or preference write",
      );
      ok(!/123456|audience|revision|goal/.test(JSON.stringify(history.state)), "proposal in history");
    } finally {
      await p.stop();
    }
  });
test("MI6 guide cannot appear without an offer or survive a changed revision", async () => {
  const a = guideFixture(guideReply, false);
  try {
    await a.press("Campaigns");
    await a.at("app");
    ok(!a.find("Compare layouts"), "no grant");
  } finally {
    await a.stop();
  }
  const p = guideFixture(guideReply);
  try {
    await p.press("Campaigns");
    await p.press("Compare layouts");
    await p.press("Explore the app");
    await until("ready", () => !!p.find("Use for this visit"));
    p.change();
    await p.press("Use for this visit");
    await p.at("app");
    same(p.order()[0], "Template", "stale result");
    ok(!p.find("Restore original order"), "not accepted");
  } finally {
    await p.stop();
  }
});
for (const [label, outcome] of [
  ["absent", rows({ state: "unavailable" })],
  ["offline", { kind: "unreachable" }],
  ["extra fields", rows({ state: "suggested", subject: "audience", effect: "untrusted text" })],
  ["unreachable", rows({ state: "suggested", subject: "sales" })],
] as const) {
  test("MI6 guide preserves baseline when " + label, async () => {
    const p = guideFixture((args) => (args.action === "ask" ? rows({ state: "waiting", ticket: "22" }) : outcome));
    try {
      await p.press("Campaigns");
      await p.press("Compare layouts");
      await p.press("Explore the app");
      await until("safe fallback", () => !!p.find("Try again"));
      ok(!p.find("Use for this visit") && !p.host.textContent?.includes("untrusted"), "untrusted suggestion");
      await p.press("Back");
      await p.at("app");
      same(p.order()[0], "Template", "baseline available");
    } finally {
      await p.stop();
    }
  });
}

test("MI6 guide cancels outstanding work when leaving and ignores a late result", async () => {
  const pending = later<ReturnType<typeof rows>>();
  let polls = 0,
    cancels = 0;
  const p = guideFixture((args) => {
    if (args.action === "ask") return rows({ state: "waiting", ticket: "231" });
    if (args.action === "poll") {
      polls++;
      return pending.call();
    }
    if (args.action === "cancel") cancels++;
    return rows({ state: "unavailable" });
  });
  try {
    await p.press("Campaigns");
    await p.press("Compare layouts");
    await p.press("Explore the app");
    await until("started", () => polls === 1);
    await p.press("Back");
    await p.at("app");
    pending.answer(rows({ state: "suggested", subject: "audience" }));
    await settled();
    same(cancels, 1, "cancelled once");
    same(p.order()[0], "Template", "no late change");
    ok(!p.find("Use for this visit"), "no stale preview");
  } finally {
    await p.stop();
  }
});
test("MI6 guide ignores a result after a permission change while waiting", async () => {
  const pending = later<ReturnType<typeof rows>>();
  let polling = false;
  const p = guideFixture((args) => {
    if (args.action === "ask") return rows({ state: "waiting", ticket: "42" });
    polling = true;
    return pending.call();
  });
  try {
    await p.press("Campaigns");
    await p.press("Compare layouts");
    await p.press("Explore the app");
    await until("poll", () => polling);
    p.change();
    pending.answer(rows({ state: "suggested", subject: "audience" }));
    await p.at("home");
    ok(!p.find("Use for this visit"), "stale suggestion");
  } finally {
    await p.stop();
  }
});
test("MI6 guide single choice uses a checked rule with no inference request", async () => {
  const p = navigatorAt({
    myApps: catalogue([campaigns]),
    appForMe: rows({
      version: 1,
      scope: stamp,
      revision: stamp,
      app: {
        ...campaigns,
        tasks: [
          listTask,
          {
            ...listTask,
            id: "delivery.check",
            intent: "check",
            subject: "delivery",
            operation: "campaignSendingReadiness",
          },
        ],
      },
      guide: {
        revision: stamp,
        goals: ["explore", "setup"],
        candidates: { explore: ["template"], setup: ["delivery"] },
      },
    }),
  });
  try {
    await p.press("Campaigns");
    await p.press("Compare layouts");
    await p.press("Check settings");
    await p.press("Use for this visit");
    await p.at("app");
    ok(!p.api.calls.some((c) => c.includes("interfaceGuide")), "unneeded inference");
    ok(p.host.querySelector("li[data-item]")?.textContent?.includes("Delivery"), "wrong starting group");
  } finally {
    await p.stop();
  }
});

test("MI6 guide deadline clears a stalled poll even when the transport ignores abort", async () => {
  const pending = later<ReturnType<typeof rows>>();
  let polling = false,
    cancelled = 0;
  const p = guideFixture((args) => {
    if (args.action === "ask") return rows({ state: "waiting", ticket: "42" });
    if (args.action === "cancel") {
      cancelled++;
      return rows({ state: "unavailable" });
    }
    polling = true;
    return pending.call();
  });
  const original = window.setTimeout;
  let expire: (() => void) | undefined;
  try {
    await p.press("Campaigns");
    await p.press("Compare layouts");
    window.setTimeout = ((fn: TimerHandler, ms?: number, ...args: unknown[]) => {
      if (ms === 30000 && typeof fn === "function") {
        expire = () => fn();
        return 0;
      }
      return original(fn, ms, ...args);
    }) as typeof window.setTimeout;
    await p.press("Explore the app");
    await until("active", () => polling && !!expire);
    expire!();
    await until("timeout fallback", () => !!p.find("Try again"));
    pending.answer(rows({ state: "suggested", subject: "audience" }));
    await settled();
    same(cancelled, 1, "one cancellation");
    ok(!p.find("Use for this visit"), "late result");
  } finally {
    window.setTimeout = original;
    await p.stop();
  }
});
