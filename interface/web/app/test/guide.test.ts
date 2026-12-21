// Exercise the guide with the same signed-in harness and real browser
// history as other generated steps.
import { test, ok, same } from "./harness";
import { later, rows, settled, type ApiAnswer } from "./fakes";
import { navigatorAt, catalogue, campaigns, declared, stamp, listTask, until, summary } from "./signedin.test";

function guideFixture(result: ApiAnswer, enabled = true, documented = false) {
  let revision = stamp;
  const tasks = [listTask, { ...listTask, id: "audiences.list", subject: "audience", operation: "audiences" }];
  const page = navigatorAt({
    myApps: catalogue([campaigns]),
    interfaceAppForMe: () =>
      rows({
        version: 1,
        scope: stamp,
        revision,
        app: { ...campaigns, ...declared(campaigns, tasks), tasks, workflows: [{ id: "campaigns.links", title: "Private links" }] },
        guide: enabled
          ? { revision, documented, goals: ["explore"], candidates: { explore: ["template", "audience"] } }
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
      same(base[0], "Templates", "default first");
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
      await p.press("Audiences");
      await p.at("records");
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
    same(p.order()[0], "Templates", "stale result");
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
      same(p.order()[0], "Templates", "baseline available");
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
    same(p.order()[0], "Templates", "no late change");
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
    interfaceAppForMe: rows({
      version: 1,
      scope: stamp,
      revision: stamp,
      app: {
        ...campaigns,
        ...declared(campaigns, [listTask, { ...listTask, id: "delivery.check", intent: "check", subject: "delivery" }]),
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

function docFixture(component: string, subject = "audience") {
  return guideFixture(
    (args) =>
      args.action === "ask"
        ? rows({ state: "waiting", ticket: "5678" })
        : rows({
            state: "suggested",
            presentation: {
              heading: "Messages and recipients",
              component,
              groups: [
                { subject: "template", group: "Messages", explanation: "Template summaries without message bodies." },
                { subject, group: "Recipients", explanation: "Audiences, newest first." },
              ],
            },
          }),
    true,
    true,
  );
}
for (const [width, component] of [
  [390, "notes"],
  [1160, "facts"],
] as const)
  test("MI6 docs use reviewed " + component + " at " + width, async () => {
    const p = docFixture(component);
    try {
      p.host.style.width = width + "px";
      await p.press("Campaigns");
      await p.at("app");
      const original = p.host.textContent;
      const style = () => [p.host.dataset.density, p.host.dataset.look, p.host.dataset.mode];
      const before = style();
      await p.press("Compare layouts");
      ok(!p.api.calls.some((c) => c.includes("interfaceGuide")), "no automatic model call");
      await p.press("Explain and group actions");
      await until("doc comparison", () => !!p.find("Use for this visit"));
      for (const copy of [
        "Current heading",
        "Suggested heading",
        "Messages and recipients",
        "Audiences, newest first.",
        component === "facts" ? "Reference list" : "Inline notes",
      ])
        ok(p.host.textContent!.includes(copy), "missing " + copy);
      ok(p.host.scrollWidth <= p.host.clientWidth + 1, "comparison overflow");
      await p.press("Use for this visit");
      await p.at("app");
      const items = () => [...p.host.querySelectorAll("li[data-item]")].map((i) => i.textContent!);
      ok(
        p.host.textContent!.includes("Messages and recipients") &&
          p.host.textContent!.includes("without message bodies"),
        "missing explanation",
      );
      same(items()[0]!.includes("without message bodies"), component === "notes", "component");
      ok(
        items()[0]!.includes("Messages") && items()[1]!.includes("Recipients") && items()[2]!.includes("Protected"),
        "pinned controls",
      );
      same(style(), before, "user appearance");
      await p.press("Audiences");
      await p.at("records");
      ok(!p.host.textContent!.includes("Messages and recipients"), "presentation leaked to next step");
      await p.press("Back");
      await p.at("app");
      await p.press("Restore original layout");
      await until("original", () => p.host.textContent === original);
      ok(!/heading|ticket|5678|recipients/i.test(JSON.stringify(history.state)), "no persisted draft");
      ok(
        !p.api.calls.some((c) => /interfaceLookSet|mutation |campaignSave|interfaceOwnChoiceSet/.test(c)),
        "no writes",
      );
    } finally {
      await p.stop();
    }
  });
for (const [label, component, subject] of [
  ["unknown component", "form", "audience"],
  ["protected workflow", "notes", "ownership"],
  ["duplicate", "facts", "template"],
] as const)
  test("MI6 docs reject " + label, async () => {
    const p = docFixture(component, subject);
    try {
      await p.press("Campaigns");
      await p.press("Compare layouts");
      await p.press("Explain and group actions");
      await until("fallback", () => !!p.find("Try again"));
      ok(!p.find("Use for this visit"), "accepted");
    } finally {
      await p.stop();
    }
  });
test("MI6 docs invalidate acceptance on preference or grant change", async () => {
  const p = docFixture("notes");
  try {
    await p.press("Campaigns");
    await p.press("Compare layouts");
    await p.press("Explain and group actions");
    await until("proposal", () => !!p.find("Use for this visit"));
    p.change();
    await p.press("Use for this visit");
    await p.at("app");
    ok(
      !p.find("Restore original layout") && !p.host.textContent!.includes("Messages and recipients"),
      "stale presentation",
    );
  } finally {
    await p.stop();
  }
});

test("MI6 docs group related actions without changing their targets", async () => {
  const names = ["template", "audience", "delivery", "journey", "sender"];
  const groups = ["Messages", "People", "Delivery", "Messages", "People"];
  const tasks = names.map((subject) => ({ ...listTask, subject, id: subject + ".list", operation: subject }));
  const p = navigatorAt({
    myApps: catalogue([campaigns]),
    interfaceAppForMe: () =>
      rows({
        version: 1,
        scope: stamp,
        revision: stamp,
        app: {
          ...campaigns,
          ...declared(campaigns, tasks),
          tasks,
          workflows: [{ id: "campaigns.links", title: "Private links" }],
        },
        guide: { documented: true, revision: stamp, goals: ["explore"], candidates: { explore: names } },
      }),
    interfaceGuide: (args) =>
      args.action === "ask"
        ? rows({ state: "waiting", ticket: "42" })
        : rows({
            state: "suggested",
            presentation: {
              heading: "Messages, people and delivery",
              component: "notes",
              groups: names.map((subject, i) => ({ subject, group: groups[i], explanation: "Find " + subject + "." })),
            },
          }),
  });
  try {
    await p.press("Campaigns");
    await p.at("app");
    const items = () => [...p.host.querySelectorAll("li[data-item]")].map((i) => i.textContent!);
    const original = items();
    await p.press("Compare layouts");
    await p.press("Explain and group actions");
    await p.press("Use for this visit");
    await p.at("app");
    const rendered = items();
    for (const [slot, source] of [0, 3, 1, 4, 2].entries()) {
      ok(
        rendered[slot]!.includes("Find " + names[source] + ".") && rendered[slot]!.includes(groups[source]!),
        "group " + slot,
      );
    }
    same(rendered.at(-1), original.at(-1), "private entry");
    await p.press("Journeys");
    await p.at("actions");
    ok(p.host.textContent!.includes("Journey"), "unchanged destination");
  } finally {
    await p.stop();
  }
});

// Kits are a kind, and a page lists the files made from kits beside a task
// of the kits: that page carries the tasks of both documented subjects.
test("MI7 docs explain an entry that carries the tasks of two documented subjects", async () => {
  const branding = summary("branding", "Branding");
  const task = (id: string, subject: string, intent: string, effect: string) =>
    ({ id, operation: id.split(".")[0], channel: "builtin", subject, intent, effect, inputs: [] });
  const tasks = [
    task("brandKitList.list", "brand kit", "list", "List brand kits."),
    task("brandKitResolve.read", "brand kit", "read", "Read a brand kit."),
    task("brandKitResolve.default", "brand kit", "default", "Show the account's default kit."),
    task("brandOutputList.list", "brand outputs", "list", "List the files made from a kit."),
  ];
  const kits = { subject: "brand kit", group: "Kits", explanation: "Browse active kits, including the account default." };
  const files = { subject: "brand outputs", group: "Files", explanation: "Find the files made from a kit for each platform." };
  const p = navigatorAt({
    myApps: catalogue([branding]),
    interfaceAppForMe: () =>
      rows({
        version: 1,
        scope: stamp,
        revision: stamp,
        app: {
          ...branding,
          kinds: [{ id: "kit", name: "brand kit", plural: "brand kits", list: "brandKitList.list", read: "brandKitResolve.read" }],
          pages: [{ id: "default", name: "Default kit", tasks: ["brandKitResolve.default", "brandOutputList.list"] }],
          tasks,
          workflows: [],
        },
        guide: { documented: true, revision: stamp, goals: ["explore"], candidates: { explore: ["brand kit", "brand outputs"] } },
      }),
    interfaceGuide: (args) =>
      args.action === "ask"
        ? rows({ state: "waiting", ticket: "77" })
        : rows({ state: "suggested", presentation: { heading: "Kits and files", component: "notes", groups: [kits, files] } }),
  });
  const items = () => [...p.host.querySelectorAll("li[data-item]")].map((i) => i.textContent!);
  try {
    await p.press("Branding");
    await p.at("app");
    const labels = [...p.host.querySelectorAll("li[data-item] .mi-item-label")].map((l) => l.textContent);
    same(labels, ["Brand kits", "Default kit"], "the kind, then the page");
    await p.press("Compare layouts");
    await p.press("Explain and group actions");
    await until("the proposal", () => !!p.find("Use for this visit") || !!p.find("Try again"));
    ok(p.find("Use for this visit"), "the explanation was refused for an entry of two documented subjects");
    for (const said of ["Kits · Brand kits", "Kits · Default kit", "Files · Default kit", kits.explanation, files.explanation])
      ok(p.host.textContent!.includes(said), "the proposal leaves out " + said);
    await p.press("Use for this visit");
    await p.at("app");
    const [kind, page] = items();
    ok(kind!.includes("Kits") && kind!.includes(kits.explanation) && !kind!.includes(files.explanation), "the kind's group and note");
    ok(page!.includes("Kits") && !page!.includes("Files"), "the page's group: that of its first subject");
    ok(page!.includes(kits.explanation) && page!.includes(files.explanation), "the page's note: both explanations");
    await p.press("Default kit");
    await p.at("actions");
    same(location.pathname, "/apps/branding/default", "the page's own address");
  } finally {
    await p.stop();
  }
});
