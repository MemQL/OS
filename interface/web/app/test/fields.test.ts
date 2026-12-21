// Field explanations for one permitted table, record or form. The server
// offers a view and writes every word; the browser only places that text
// beside what the page already shows, for this visit.
import { test, ok, same } from "./harness";
import { fakeApi, later, rows, settled, type ApiAnswer } from "./fakes";
import { navigatorAt, catalogue, campaigns, stamp, until, audienceList, audienceTask } from "./signedin.test";
import { explainFields, explainRows, explainStep, type Selection } from "../src/flow/guide";
import type { Description, Page, Target } from "../src/flow/destinations";

// The installed list projects these outputs, as discovery reports them.
const audienceRows = { ...audienceList, outputs: ["id", "name", "status", "confirmation"] };
const audienceRead = {
  ...audienceList,
  id: "audienceById.read",
  operation: "audienceById",
  intent: "read",
  shape: "one",
  effect: "Show the audience.",
  outputs: ["id", "name", "description", "status", "confirmation"],
  inputs: [{ name: "audienceId", source: "record", type: "string", required: true }],
};
const meanings = {
  status: [
    { value: "active", meaning: "Available for new journeys" },
    { value: "archived", meaning: "Kept with its history and not offered to new journeys" },
  ],
  confirmation: [
    { value: "none", meaning: "New members join without confirming" },
    { value: "required", meaning: "New members wait until they confirm by email" },
  ],
};
// The server explains only a task's own fields: a list has no description.
function presentation(kind: string, component: string, values = true) {
  return {
    kind,
    component,
    fields: [
      { field: "name", label: "Name", explanation: "A short name for the audience." },
      { field: "description", label: "Description", explanation: "Who belongs and how they join." },
      {
        field: "status",
        label: "Status",
        explanation: "Whether new journeys can use it.",
        ...(values ? { values: meanings.status } : {}),
      },
      {
        field: "confirmation",
        label: "Confirmation",
        explanation: "Whether new members confirm by email.",
        ...(values ? { values: meanings.confirmation } : {}),
      },
    ].filter((f) => kind !== "table" || f.field !== "description"),
  };
}
const suggest =
  (fields: unknown): ApiAnswer =>
  (args) =>
    args.action === "ask" ? rows({ state: "waiting", ticket: "908172" }) : rows({ state: "suggested", fields });

type Offer = { task: string; kind: string; revision: string };
function site(result: ApiAnswer, offers?: (record: boolean, revision: string) => unknown) {
  const data = { id: "chosen", name: "Summer", description: "A note", status: "active", confirmation: "required" };
  let revision = "e".repeat(64),
    changes = 0;
  const saved: Record<string, string | number>[] = [];
  const named = (t: ReturnType<typeof audienceTask>) => ({
    ...t,
    inputs: t.inputs.map((i) =>
      i.name === "name" ? { ...i, description: "Choose a short name, such as Product updates." } : i,
    ),
  });
  const standard = (record: boolean): Offer[] =>
    record
      ? [
          { task: "audienceById.read", kind: "record", revision },
          { task: "campaignSaveAudience.edit", kind: "form", revision },
        ]
      : [
          { task: "audiences.list", kind: "table", revision },
          { task: "campaignSaveAudience.create", kind: "form", revision },
        ];
  const page = navigatorAt({
    myApps: catalogue([campaigns]),
    interfaceAppForMe: (args) =>
      rows({
        version: 1,
        scope: stamp,
        revision: stamp,
        app: {
          ...campaigns,
          workflows: [],
          tasks: [
            audienceRows,
            named(audienceTask("new")),
            ...(args.recordId ? [audienceRead, named(audienceTask(stamp))] : []),
          ],
        },
        views: offers ? offers(!!args.recordId, revision) : standard(!!args.recordId),
      }),
    audiences: () => rows({ ...data }),
    audienceById: () => rows({ ...data }),
    campaignSaveAudience: (args) => {
      saved.push({ ...args });
      Object.assign(data, { ...args, id: args.audienceId });
      return rows({ audienceId: args.audienceId, status: args.status, saved: true });
    },
    interfaceGuide: result,
  });
  const text = () => page.host.textContent ?? "";
  const items = () => [...page.host.querySelectorAll("li[data-item]")].map((r) => r.textContent ?? "");
  const facts = () =>
    [...page.host.querySelectorAll(".mi-facts dt")].map((d) => [d.textContent, d.nextElementSibling?.textContent]);
  // A note is its own description of the term, after the value and never inside it.
  const notes = () =>
    [...page.host.querySelectorAll(".mi-facts dt")].flatMap((d) => {
      const n = d.nextElementSibling?.nextElementSibling;
      return n?.matches("dd.mi-note") ? [[d.textContent, n.textContent]] : [];
    });
  const asked = () => page.api.calls.filter((c) => c.includes("interfaceGuide") && c.includes('action: "ask"'));
  const write = /^(?:mutation |\w+ (?:interfaceLookSet|interfaceOwnChoiceSet|campaignSave\w*)\()/;
  const writes = () => page.api.calls.filter((c) => write.test(c));
  const field = (name: string) =>
    page.host.querySelector<HTMLInputElement | HTMLTextAreaElement>('[name="' + name + '"]')!;
  return {
    ...page,
    notes,
    saved,
    text,
    items,
    facts,
    asked,
    writes,
    field,
    change() {
      revision = "fdcb"[changes++ % 4]!.repeat(64);
    },
    async table() {
      await page.press("Campaigns");
      await page.press("Audience");
      await page.press("List audiences");
      await page.at("records");
    },
    async record() {
      await this.table();
      await page.press("Summer");
      await page.at("record");
    },
    async explain() {
      const before = asked().length;
      await page.press("Explain fields");
      await page.at("fields");
      same(asked().length, before, "a model call before asking");
      await page.press("Ask Fleet");
      await until("proposal", () => !!page.find("Use for this visit") || !!page.find("Try again"));
    },
  };
}

test("MI6 fields explain a permitted table for one visit at 390 and 1160", async () => {
  const p = site(suggest(presentation("table", "notes")));
  const fits = () => p.host.scrollWidth <= p.host.clientWidth + 1;
  try {
    p.host.style.width = "390px";
    await p.table();
    const before = p.items();
    ok(before[0]!.includes("Summer") && before[0]!.includes("active"), "baseline row");
    ok(!p.api.calls.some((c) => c.includes("interfaceGuide")), "no automatic model call");
    await p.explain();
    const ask = p.asked()[0]!;
    ok(
      ask.includes('goal: "fields"') &&
        ask.includes('task: "audiences.list"') &&
        ask.includes('revision: "' + "e".repeat(64) + '"') &&
        !ask.includes("recordId"),
      "request " + ask,
    );
    for (const copy of ["Inline notes", "Status", "Available for new journeys"])
      ok(p.text().includes(copy), "preview lacks " + copy);
    ok(!p.text().includes("A short name") && !p.text().includes("confirm by email"), "a field the table does not show");
    ok(fits(), "preview overflow at 390");
    await p.press("Use for this visit");
    await p.at("records");
    const after = p.items();
    same(after.length, before.length, "rows");
    ok(after[0]!.includes("Summer") && after[0]!.includes("active · Available for new journeys"), "note " + after[0]);
    ok(p.find("Summer"), "row label");
    ok(fits(), "page overflow at 390");
    p.host.style.width = "1160px";
    ok(fits(), "page overflow at 1160");
    await p.press("Summer");
    await p.at("record");
    await p.press("Back");
    await p.at("records");
    ok(p.items()[0]!.includes("Available for new journeys"), "lost for this visit");
    await p.press("Hide explanations");
    await until("restored", () => JSON.stringify(p.items()) === JSON.stringify(before));
    ok(!p.find("Hide explanations"), "still offered");
    same(p.asked().length, 1, "one request");
    same(p.writes(), [], "a write or saved preference");
    ok(!/908172|fields|Available|revision/.test(JSON.stringify(history.state) + location.href), "proposal in history");
  } finally {
    await p.stop();
  }
});

test("MI6 fields add a reference list or inline notes to a permitted record", async () => {
  let component = "facts";
  const p = site((args) =>
    args.action === "ask"
      ? rows({ state: "waiting", ticket: "908172" })
      : rows({ state: "suggested", fields: presentation("record", component) }),
  );
  try {
    await p.record();
    await p.press("View audience");
    await p.at("details");
    const before = p.facts();
    same(
      before,
      [
        ["Name", "Summer"],
        ["Description", "A note"],
        ["Status", "active"],
        ["Confirmation", "required"],
      ],
      "baseline facts",
    );
    await p.explain();
    const ask = p.asked()[0]!;
    ok(
      ask.includes('task: "audienceById.read"') &&
        ask.includes('recordId: "chosen"') &&
        ask.includes('recordType: "audience"'),
      "request " + ask,
    );
    ok(p.text().includes("Reference list") && p.text().includes("Whether new members confirm by email."), "preview");
    await p.press("Use for this visit");
    await p.at("details");
    const after = p.facts();
    same(after.slice(0, before.length), before, "record facts changed");
    same(
      after.slice(before.length),
      [
        ["About name", "A short name for the audience."],
        ["About description", "Who belongs and how they join."],
        [
          "About status",
          "Whether new journeys can use it. Active: Available for new journeys. Archived: Kept with its history and not offered to new journeys.",
        ],
        [
          "About confirmation",
          "Whether new members confirm by email. None: New members join without confirming. Required: New members wait until they confirm by email.",
        ],
      ],
      "reference list",
    );
    same(p.notes(), [], "notes with a reference list");
    await p.press("Hide explanations");
    await until("restored", () => JSON.stringify(p.facts()) === JSON.stringify(before));
    component = "notes";
    await p.explain();
    ok(p.text().includes("Inline notes"), "notes preview");
    await p.press("Use for this visit");
    await p.at("details");
    same(p.facts(), before, "values changed by inline notes");
    same(
      p.notes(),
      [
        ["Name", "A short name for the audience."],
        ["Description", "Who belongs and how they join."],
        ["Status", "Available for new journeys"],
        ["Confirmation", "New members wait until they confirm by email"],
      ],
      "inline notes",
    );
    await p.press("Hide explanations");
    await until("restored", () => JSON.stringify(p.facts()) === JSON.stringify(before));
    same(p.notes(), [], "notes after hiding");
    same(p.writes(), [], "a write");
  } finally {
    await p.stop();
  }
});

test("MI6 fields explain a permitted form without changing its controls, draft or save", async () => {
  const p = site(suggest(presentation("form", "notes")));
  try {
    await p.record();
    await p.press("Edit");
    await p.at("edit");
    const declared = "Choose a short name, such as Product updates.";
    const hint = (name: string) => {
      const f = p.field(name);
      return f ? p.host.querySelector("#" + CSS.escape(f.id + "-hint"))?.textContent : undefined;
    };
    const controls = () =>
      [...p.host.querySelectorAll<HTMLInputElement>("label, legend, input, textarea")].map((e) =>
        [e.tagName, e.textContent, e.name, e.type === "radio" ? e.value : ""].join("|"),
      );
    const buttons = () => [...p.host.querySelectorAll("button")].map((b) => b.textContent);
    same(hint("name"), declared, "declared hint");
    const original = controls();
    const actions = buttons();
    p.field("name").value = "Winter";
    await p.explain();
    const ask = p.asked()[0]!;
    ok(ask.includes('task: "campaignSaveAudience.edit"') && ask.includes('recordId: "chosen"'), "form request " + ask);
    await p.press("Use for this visit");
    await p.at("edit");
    same(p.field("name").value, "Winter", "draft lost");
    same(hint("name"), declared + " A short name for the audience.", "declared hint kept first");
    const status = p.host.querySelector<HTMLElement>('fieldset[aria-describedby]:has(input[value="archived"])');
    ok(
      status?.textContent?.includes(
        "Whether new journeys can use it. Active: Available for new journeys. Archived: Kept with its history and not offered to new journeys.",
      ),
      "choice guidance",
    );
    same(controls(), original, "fields, labels or options changed");
    same(buttons().slice(0, actions.length), actions, "existing actions moved");
    await p.press("Hide explanations");
    await until("restored hint", () => hint("name") === declared);
    same(controls(), original, "restored controls");
    await p.explain();
    await p.press("Use for this visit");
    await p.at("edit");
    await until("explained again", () => hint("name") !== declared);
    await p.press("Review");
    await p.at("review");
    ok(p.text().includes("Winter") && !p.text().includes("A short name for the audience."), "review summary");
    await p.press("Confirm");
    await p.at("record");
    same(p.saved.length, 1, "one save");
    same(
      [p.saved[0]!.name, p.saved[0]!.status, p.saved[0]!.confirmation, p.saved[0]!.expectedVersion],
      ["Winter", "active", "required", stamp],
      "saved values",
    );
    same(p.asked().length, 2, "requests");
  } finally {
    await p.stop();
  }
});

test("MI6 fields keep a form's reference list beside its fields", async () => {
  const p = site(suggest(presentation("form", "facts", false)));
  try {
    await p.table();
    await p.press("Back");
    await p.at("actions");
    await p.press("Create");
    await p.at("edit");
    await p.explain();
    ok(!p.asked()[0]!.includes("recordId"), "create request names a record");
    await p.press("Use for this visit");
    await p.at("edit");
    same(
      p.facts().filter(([label]) => label?.startsWith("About")),
      [
        ["About audience name", "A short name for the audience."],
        ["About description", "Who belongs and how they join."],
        ["About email confirmation for new members", "Whether new members confirm by email."],
        ["About status", "Whether new journeys can use it."],
      ],
      "form reference list",
    );
    ok(!p.host.querySelector("#" + CSS.escape(p.field("description").id + "-hint")), "notes added");
    await p.press("Hide explanations");
    await until("restored", () => !p.facts().some(([label]) => label?.startsWith("About")));
    same(p.writes(), [], "a write");
  } finally {
    await p.stop();
  }
});

// The checks below need no navigation. They call the guide directly, so
// they spend none of the browser's history budget.
const revision = "e".repeat(64);
const tableTarget: Target = { app: "campaigns", subject: "audience", list: "audiences.list" };
const recordTarget: Target = {
  app: "campaigns",
  subject: "audience",
  list: "audiences.list",
  task: "audienceById.read",
  record: { recordId: "chosen", recordType: "audience" },
};
const described = (views: unknown, record = false) =>
  ({
    ...campaigns,
    revision: stamp,
    workflows: [],
    tasks: [audienceRows, audienceTask("new"), ...(record ? [audienceRead, audienceTask(stamp)] : [])],
    views,
  }) as unknown as Description;

const bad = (change: (p: ReturnType<typeof presentation>) => unknown) => change(presentation("table", "notes"));
const each = (change: object) => bad((p) => ({ ...p, fields: p.fields.map((f) => ({ ...f, ...change })) }));
test("MI6 fields reject malformed or unshown explanations", async () => {
  let current: unknown;
  const pages: Page[] = [];
  const saved = new Map<string, Selection>();
  const api = fakeApi({
    interfaceGuide: (args) =>
      args.action === "ask" ? rows({ state: "waiting", ticket: "4" }) : rows({ state: "suggested", fields: current }),
  });
  const d = described([{ task: "audiences.list", kind: "table", revision }]);
  let backs = 0;
  explainFields({
    api,
    d,
    target: tableTarget,
    signal: new AbortController().signal,
    saved,
    draw: (page) => pages.push(page),
    back: () => backs++,
    reread: async () => d,
    reset: () => {
      throw Error("reset");
    },
  });
  const last = () => pages.at(-1)!;
  const ask = async (fields: unknown) => {
    current = fields;
    const polls = api.calls.length;
    last().panel!.choose("ask");
    await until("answer", () => api.calls.length >= polls + 2 && !last().lead!.startsWith("Asking"));
    return last().panel!.controls.map(([id]) => id);
  };
  same(api.calls, [], "asked before the person chose to");
  for (const [label, fields] of [
    ["another kind", presentation("form", "notes")],
    ["unknown component", presentation("table", "inline")],
    ["extra key", bad((p) => ({ ...p, heading: "Audiences" }))],
    ["markup", each({ explanation: "<b>Bold</b>" })],
    ["a lowercase explanation", each({ explanation: "whether." })],
    ["duplicate field", bad((p) => ({ ...p, fields: [...p.fields, p.fields[2]] }))],
    ["unknown value", each({ values: [{ value: "Active", meaning: "X" }] })],
    ["empty values", each({ values: [] })],
    ["an extra value key", each({ values: [{ value: "active", meaning: "Yes", note: "x" }] })],
    ["no shown field", bad((p) => ({ ...p, fields: p.fields.filter((f) => f.field !== "status") }))],
    [
      "a field the task does not permit",
      bad((p) => ({
        ...p,
        fields: [...p.fields, { field: "ownerUserId", label: "Owner", explanation: "Who owns it." }],
      })),
    ],
    ["absent", undefined],
  ] as const) {
    same(await ask(fields), ["ask"], "accepted " + label);
    ok(last().lead!.startsWith("No suggestion"), "fallback for " + label);
    same(saved.size, 0, "saved " + label);
  }
  same(await ask(presentation("table", "notes")), ["accept", "keep"], "a valid proposal");
  same(
    last().panel!.facts,
    [
      ["Display", "Inline notes"],
      [
        "Status",
        "Whether new journeys can use it. Active: Available for new journeys. Archived: Kept with its history and not offered to new journeys.",
      ],
    ],
    "only the shown field",
  );
  last().panel!.choose("accept");
  same([...saved.keys()], ["campaigns audiences.list "], "accepted key");
  same(backs, 1, "returned");
  const asks = () => api.calls.filter((c) => c.includes('action: "ask"')).length;
  same(asks(), 13, "one request per choice");

  // A form keeps to its own inputs and their choices.
  const form = described([{ task: "campaignSaveAudience.create", kind: "form", revision }]);
  explainFields({
    api,
    d: form,
    target: { app: "campaigns", subject: "audience", task: "campaignSaveAudience.create" },
    signal: new AbortController().signal,
    saved,
    draw: (page) => pages.push(page),
    back: () => backs++,
    reread: async () => form,
    reset: () => {
      throw Error("reset");
    },
  });
  const valid = presentation("form", "notes");
  const changed = (field: string, values: unknown) => ({
    ...valid,
    fields: valid.fields.map((f) => (f.field === field ? { ...f, values } : f)),
  });
  for (const [label, fields] of [
    ["a value outside its input's choices", changed("status", [{ value: "paused", meaning: "Paused" }])],
    ["values for a free text input", changed("name", [{ value: "summer", meaning: "Summer" }])],
  ] as const) {
    same(await ask(fields), ["ask"], "accepted " + label);
    same(saved.size, 1, "saved " + label);
  }
  same(await ask(valid), ["accept", "keep"], "a valid form proposal");
  same(asks(), 16, "one request per form choice");

  // An offer that changed while Fleet answered leaves the page as it was.
  let resets = 0;
  const moved = described([{ task: "audiences.list", kind: "table", revision: "d".repeat(64) }]);
  explainFields({
    api,
    d,
    target: tableTarget,
    signal: new AbortController().signal,
    saved,
    draw: (page) => pages.push(page),
    back: () => backs++,
    reread: async () => moved,
    reset: () => resets++,
  });
  current = presentation("table", "notes");
  last().panel!.choose("ask");
  await until("reset", () => resets === 1);
  ok(!last().panel!.controls.some(([id]) => id === "accept"), "a proposal for a changed offer");
  same([...saved.keys()], ["campaigns audiences.list "], "saved for a changed offer");
});

test("MI6 fields are offered only by a well-formed offer for the drawn view", () => {
  const offer = (views: unknown, target = tableTarget) => {
    const page: Page = { step: "records", title: "Select an audience", path: "Home / Campaigns", choices: [] };
    explainRows(page, described(views, !!target.record), target, new Map(), () => {}, () => {});
    return page.panel?.controls.map(([, label]) => label);
  };
  const table = { task: "audiences.list", kind: "table", revision };
  same(offer([table]), ["Explain fields"], "a valid offer");
  for (const [label, views] of [
    ["absent", undefined],
    ["not a list", { ...table }],
    ["beside one for a task not offered", [table, { task: "journeys.list", kind: "table", revision }]],
    ["another kind", [{ ...table, kind: "form" }]],
    ["an unknown kind", [{ ...table, kind: "chart" }]],
    ["malformed revision", [{ ...table, revision: "E".repeat(64) }]],
    ["extra key", [{ ...table, fields: ["name"] }]],
    ["repeated task", [table, table]],
  ] as const)
    same(offer(views), undefined, "offered when " + label);

  const step = (kind: string, views: unknown, target: Target) =>
    explainStep(
      kind,
      { id: kind === "form" ? "edit" : "details", title: "Audience", actions: [] },
      {},
      described(views, true),
      target,
      new Map(),
      () => {},
      () => {},
    )?.step.actions?.map((a) => a.label);
  const record = { task: "audienceById.read", kind: "record", revision };
  const edit = { ...recordTarget, task: "campaignSaveAudience.edit" };
  same(step("record", [record], recordTarget), ["Explain fields"], "a valid record offer");
  same(step("record", [{ ...record, kind: "table" }], recordTarget), undefined, "a record drawn from a table offer");
  same(step("form", [record], edit), undefined, "a form drawn from a record offer");
  const create = { task: "campaignSaveAudience.create", kind: "form", revision };
  same(step("form", [create], edit), undefined, "another form");
  same(
    step("form", [{ task: "campaignSaveAudience.edit", kind: "form", revision }], edit),
    ["Explain fields"],
    "a valid form offer",
  );
});

test("MI6 fields drop a saved explanation that no longer matches its offer", () => {
  const saved = new Map<string, Selection>([
    [
      "campaigns audienceById.read chosen",
      {
        revision,
        fields: {
          component: "notes",
          fields: [{ field: "status", label: "Status", explanation: "Whether new journeys can use it." }],
        },
      },
    ],
  ]);
  const draw = (rev: string, target = recordTarget) =>
    explainStep(
      "record",
      { id: "details", title: "Summer", facts: [{ id: "row0", label: "Status" }], actions: [] },
      { row0: "active" },
      described([{ task: "audienceById.read", kind: "record", revision: rev }], true),
      target,
      saved,
      () => {},
      () => {},
    );
  const note = (rev: string, target = recordTarget) => {
    const x = draw(rev, target);
    same(x?.values, { row0: "active" }, "a value changed");
    return x?.step.facts?.map((f) => f.note);
  };
  same(
    note(revision, { ...recordTarget, record: { recordId: "other", recordType: "audience" } }),
    [undefined],
    "applied to another record",
  );
  same(note(revision), ["Whether new journeys can use it."], "applied");
  same(note("d".repeat(64)), [undefined], "applied after the offer changed");
  same(saved.size, 0, "kept after the offer changed");
});

test("MI6 fields drop an explanation after its offer changes", async () => {
  const p = site(suggest(presentation("table", "notes")));
  try {
    await p.table();
    const before = p.items();
    await p.explain();
    p.change();
    await p.press("Use for this visit");
    await p.at("records");
    same(p.items(), before, "stale proposal applied");
    ok(!p.find("Hide explanations"), "stale restore control");
    await p.explain();
    await p.press("Use for this visit");
    await p.at("records");
    ok(p.items()[0]!.includes("Available for new journeys"), "fresh proposal");
    p.change();
    await p.press("Refresh");
    await until("refreshed", () => JSON.stringify(p.items()) === JSON.stringify(before));
    ok(!p.find("Hide explanations"), "restore control after a refresh");
    await p.explain();
    await p.press("Use for this visit");
    await p.at("records");
    ok(p.items()[0]!.includes("Available for new journeys"), "fresh proposal after a refresh");
    p.change();
    await p.press("Summer");
    await p.at("record");
    await p.press("Back");
    await p.at("records");
    same(p.items(), before, "kept after the offer changed");
    ok(!p.find("Hide explanations"), "restore control");
  } finally {
    await p.stop();
  }
});

test("MI6 fields cancel when leaving and ignore a late result", async () => {
  const pending = later<ReturnType<typeof rows>>();
  let polls = 0,
    cancels = 0;
  const p = site((args) => {
    if (args.action === "ask") return rows({ state: "waiting", ticket: "88" });
    if (args.action === "cancel") cancels++;
    if (args.action === "poll") {
      polls++;
      return pending.call();
    }
    return rows({ state: "unavailable" });
  });
  try {
    await p.table();
    const before = p.items();
    await p.press("Explain fields");
    await p.at("fields");
    await p.press("Ask Fleet");
    await until("polling", () => polls === 1);
    await p.press("Back");
    await p.at("records");
    pending.answer(rows({ state: "suggested", fields: presentation("table", "notes") }));
    await settled();
    same(cancels, 1, "cancelled once");
    same(p.items(), before, "late change");
    ok(!p.find("Use for this visit") && !p.find("Hide explanations"), "late proposal");
  } finally {
    await p.stop();
  }
});
