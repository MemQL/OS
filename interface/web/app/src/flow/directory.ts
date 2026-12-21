// Per-visit projections. A description can remove a destination. It cannot
// supply a new call, change the binding of an argument, or add a result field.
import {formats} from "./formats";
import type { ApiOutcome } from "../ports";
import type { Action, Field } from "../view";
import type { EditorHost } from "./editor";
import type { Page, Task } from "./destinations";

type Row = Record<string, unknown>;
type Pair = [string, string];
type Args = Record<string, string>;
const action = (id: string, label: string, primary = false): Action => ({
  id,
  does: id,
  label,
  weight: primary ? "primary" : "secondary",
});
const back = action("back", "Back");
const refresh = action("refresh", "Refresh");
const identifier = (s: unknown): s is string => typeof s === "string" && /^[A-Za-z0-9_.-]{1,128}$/.test(s);
const object = (r: unknown): r is Row => !!r && typeof r === "object" && !Array.isArray(r);
function text(v: unknown): string {
  if (typeof v === "boolean") return v ? "Yes" : "No";
  if (typeof v === "number" && Number.isFinite(v)) return String(v);
  return typeof v === "string" && v.length <= 1024 && !/[\x00-\x08\x0b-\x1f]/.test(v) ? v : "";
}
function one(res: ApiOutcome) {
  if (res.kind !== "rows" || res.rows.length !== 1 || !object(res.rows[0])) throw Error();
  return res.rows[0];
}
function currentAccounts(result: ApiOutcome) {
  const { accounts, sessionAccountId } = one(result);
  if (
    !identifier(sessionAccountId) ||
    !Array.isArray(accounts) ||
    !accounts.every((a) => object(a) && identifier(a.accountId)) ||
    new Set(accounts.map((a) => a.accountId)).size !== accounts.length ||
    !accounts.some((a) => a.accountId === sessionAccountId)
  )
    throw Error();
  return { accounts: accounts as Row[], id: sessionAccountId };
}

// Each source is name/source, or name/fixed/bool or name/fixed/time for a
// fixed true or false or a UTC instant. Optional names are person inputs
// that a reviewed read leaves unset.
const instant = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,9})?Z$/;
// What a problem says: a read that failed, a change never sent, or one sent
// with no confirmed result.
type Failed = "read" | "unsent" | "unconfirmed";
const failures: Record<Failed, [string, string]> = {
  read: ["This information is unavailable", "Try again or go back to see your current access."],
  unsent: ["No change was made", "You are offline, so nothing was sent. Try again once you are back online."],
  unconfirmed: ["Check the current result", "The change could not be confirmed. Check its current state before trying again."],
};
function checked(t: Task, channel: string, shape: string, outputs: string, sources: string, optional = "") {
  const expected = sources ? sources.split(" ") : [];
  const all = t.inputs ?? [];
  const fields = Array.isArray(all)
    ? all.filter(
        (i) =>
          !(
            (optional ? optional.split(" ") : []).includes(i.name) &&
            i.source === "input" &&
            i.type === "string" &&
            i.required === false &&
            i.value === undefined
          ),
      )
    : undefined;
  return (
    !t.adapter &&
    t.channel === channel &&
    t.shape === shape &&
    Array.isArray(t.outputs) &&
    [...t.outputs].sort().join(" ") === outputs.split(" ").sort().join(" ") &&
    !!fields &&
    fields.length === expected.length &&
    expected.every((s) => {
      const [name, source, form] = s.split("/");
      return fields.some(
        (i) =>
          i.type === (form === "bool" ? "bool" : "string") &&
          typeof i.required === "boolean" &&
          i.name === name &&
          i.source === source &&
          (source !== "fixed"
            ? i.value === undefined
            : form === "bool"
              ? typeof i.value === "boolean"
              : form === "time"
                ? typeof i.value === "string" && instant.test(i.value)
                : identifier(i.value)),
      );
    })
  );
}

function facts(pairs: Pair[]) {
  return {
    facts: pairs.map(([label], i) => ({ id: "row" + i, label })),
    values: Object.fromEntries(pairs.map(([, v], i) => ["row" + i, v])),
  };
}
const self = new Map<string, string>([
  ["currentUser", "displayName firstName lastName primaryEmail avatar"],
  ["authSessionsForSelf", "source clientLabel firstAuthenticatedAt lastActivityAt expiresAt"],
  ["authSessionsForSelfIncludingRevoked", "source clientLabel lastActivityAt expiresAt revokedAt"],
  ["badgesForSelf", "label active"],
  ["passkeysForSelf", "label active createdAt"],
  ["signInIdentitiesForSelf", "identityType label active"],
  ["patIdentitiesForSelf", "label active lastUsedAt createdAt"],
]);
const campaign = new Map<string, [string, string, string, string?]>([
  ["audienceById", ["audience", "audienceId", "id name description status confirmation"]],
  ["templateById", ["template", "templateId", "id name status purpose createdAt"]],
  ["senderIdentityById", ["sender", "senderIdentityId", "id address fromName replyTo status"]],
  ["journeyById", ["journey", "journeyId", "id name description status createdAt"]],
  ["audienceRosterSize", ["audience", "audienceId", "count atLeast"]],
  ["audienceSubscriberCount", ["audience", "audienceId", "count atLeast"]],
  ["journeyEnrollmentCounts", ["journey", "journeyId", "count atLeast", "status stepId"]],
]);
const accountArg = "accountId/account";
const kitArgs = accountArg + " kitId/record";
function title(name: string) {
  return name.charAt(0).toUpperCase() + name.slice(1).replace(/[A-Z]/g, (c) => " " + c.toLowerCase());
}
function project(h:EditorHost,row: Row, names: string): Pair[] {
  return names.split(" ").flatMap((k) => {
    if (k === "id" || k === "kitId" || k === "revision") return [];
    const value = k === "avatar" ? (row.avatar ? "Set" : "None") : text(row[k]);
    return value ? [[title(k), h.visit?.display(k,value)??value] as Pair] : [];
  });
}

// These destinations have an existing renderer or an out-of-band authority.
function route(page: Page, h: EditorHost, t?: Task) {
  const { app, task } = h.target;
  if (app === "interface") {
    const look = t && ["interfaceLookRead", "interfaceLookSet", "interfaceLookSnooze"].includes(t.operation);
    const versions =
      t && ["interfaceAppearanceRead", "interfaceAppearanceSet", "interfaceVersionList"].includes(t.operation);
    if (
      (t?.channel === "builtin" && (look || versions)) ||
      (page.step === "workflow" && (task === "interface.preview" || task === "interface.welcome"))
    ) {
      page.launch = versions ? "/screens" : "/look";
      page.launchLabel = versions ? "Open Screens" : "Open Your look";
      page.lead = t?.effect ?? "Review your display preferences.";
    }
  }
  if (page.step !== "workflow") return;
  if (task && handoffs.has(task)) page.lead = handoffs.get(task);
}

export async function openTask(h: EditorHost, page: Page, signal: AbortSignal): Promise<boolean> {
  const { api, target, offer } = h;
  const task = offer.tasks.find((t) => t.id === target.task);
  route(page, h, task);
  if (page.step === "workflow" && !page.launch && offer.id === "fleet" && target.app === "fleet" && !target.record && target.task === "fleet.pair")
    return pair(h, page, signal);
  if (page.step !== "task" || !task || page.launch || target.app !== offer.id) return false;
  const t = task,
    op = t.operation,
    app = offer.id,
    record = target.record,
    id = record?.recordId;
  const live = () => !signal.aborted && h.live();
  if (record && !identifier(id)) return false;
  // Resolve again before using a confirmation or displaying a response.
  async function permitted() {
    if (!live() || !(await h.authorized()) || !live()) return false;
    const now = await h.describe(record);
    return (
      live() &&
      now?.id === app &&
      now.revision === offer.revision &&
      JSON.stringify(now.tasks.find((v) => v.id === t.id)) === JSON.stringify(t)
    );
  }
  function reset() {
    if (live()) h.reset();
  }
  function failed(how: Failed = "read") {
    if (!live()) return;
    const [heading, lead] = failures[how];
    h.draw(
      {
        id: "problem",
        title: heading,
        lead,
        actions: [back, refresh],
      },
      {},
      {},
      (a) => (a === "back" ? h.back() : h.reload()),
    );
  }
  const accounts = async () => currentAccounts(await api.call("myAccounts", undefined, signal));
  const account = async () => ({ accountId: (await accounts()).id });
  const kit = app === "branding" && (!record || record.recordType === "kit");
  if (kit && id && t.confirm === true && (op === "brandKitSelectDefault" || op === "brandKitDelete")) {
    const select = op === "brandKitSelectDefault";
    const key = select ? "expectedDefaultId" : "expectedRevision";
    if (
      t.intent !== (select ? "default" : "archive") ||
      !checked(t, "builtin", "one", select ? "kitId isDefault" : "kitId status", kitArgs + " " + key + "/fixed")
    )
      return false;
    const expected = t.inputs!.find((i) => i.name === key)!.value as string;
    const scope = await account();
    if (!(await permitted())) {
      reset();
      return true;
    }
    const data = facts([["Brand kit", target.recordLabel || id]]);
    let busy = false;
    const save = async () => {
      if (busy || !live()) return;
      busy = true;
      try {
        if (h.offline()) return failed("unsent");
        const now = await account();
        if (now.accountId !== scope.accountId || !(await permitted())) return reset();
        if (!live() || h.offline()) return failed("unsent");
        h.invalidate();
        const answer = await api.call(op, { ...scope, kitId: id, [key]: expected }, signal);
        h.invalidate();
        if (!live()) return;
        if (answer.kind === "refused" || !(await h.authorized())) return reset();
        const row = one(answer);
        if (row.kitId !== id || (select ? row.isDefault !== true : row.status !== "archived")) return failed("unconfirmed");
        const { task, sensitive, ...parent } = target;
        h.exit(
          select ? parent : { app, subject: target.subject, list: target.list },
          select ? "Default kit changed." : "Kit archived.",
        );
      } catch {
        failed("unconfirmed");
      }
    };
    h.draw(
      {
        id: "review",
        title: select ? "Change the account default" : "Archive this kit",
        lead: t.effect,
        facts: data.facts,
        actions: [back, action("confirm", "Confirm", true), action("cancel", "Cancel")],
      },
      {},
      data.values,
      (a) => {
        if (!busy) {
          if (a === "confirm") void save();
          else if (a === "back" || a === "cancel") h.back();
        }
      },
    );
    return true;
  }
  if (record && change(h, t, page, signal, { permitted, reset, live, failed, accounts })) return true;
  if (
    app === "identity" &&
    !record &&
    (await personalEditor(h, t, signal, { permitted, reset, live, failed, accounts }))
  )
    return true;
  const personal = app === "identity" && !record ? self.get(op) : undefined;
  const detail = app === "campaigns" && id ? campaign.get(op) : undefined;
  const platform = app === "pipelines" && !record && op === "listPlatformRepositories";
  const mine = app === "identity" && !record && op === "myAccounts";
  const outputs = op === "brandOutputList";
  const brand = kit && (outputs || op === "brandKitResolve");
  const readiness = app === "campaigns" && !record && op === "campaignSendingReadiness";
  // Discovery names an adapter by its app and marks the task's channel.
  const settings = app === "fleet" && !record && op === "fleetSettings" && t.intent === "read" && t.adapter === "fleet.settings";
  if (
    !(
      (personal && t.intent === "read" && checked(t, "query", op === "currentUser" ? "one" : "many", personal, "")) ||
      (platform && t.intent === "list" && checked(t, "builtin", "many", "repositories", "")) ||
      (mine && t.intent === "list" && checked(t, "session", "one", "accounts sessionAccountId", "")) ||
      (brand &&
        checked(
          t,
          "builtin",
          "one",
          outputs ? "kitId revision outputs" : "kitId name revision isDefault offered",
          id ? kitArgs : accountArg,
        )) ||
      (detail && detail[0] === record?.recordType && checked(t, "query", "one", detail[2], detail[1] + "/record", detail[3])) ||
      (readiness && checked(t, "builtin", "one", "ready reason", accountArg)) ||
      (settings && checked({ ...t, adapter: undefined }, "adapter", "one", "settings", ""))
    )
  )
    return false;

  const history: (string | undefined)[] = [undefined];
  let busy = false,
    offset = 0;
  async function read() {
    if (busy || !live()) return;
    busy = true;
    try {
      if (h.offline()) return failed();
      if (!(await permitted())) return reset();
      let pairs: Pair[] = [];
      let next: string | undefined;
      if (mine) {
        const { accounts: list, id } = await accounts();
        pairs = list.map((r) => [
          text(r.name) || String(r.accountId),
          [text(r.role), r.accountId === id ? "Current" : ""].filter(Boolean).join(" · "),
        ]);
      } else if (platform) {
        const repos = one(await api.call("listPlatformRepositories", undefined, signal)).repositories;
        if (!Array.isArray(repos)) throw Error();
        pairs = repos.map((r) => {
          if (!object(r) || !identifier(r.name)) throw Error();
          return [r.name, text(r.version) || "Version unavailable"];
        });
      } else if (brand || readiness) {
        const args = await account();
        if (!live()) return;
        const result = one(await api.call(op, id ? { ...args, kitId: id } : args, signal));
        if (brand && (!identifier(result.kitId) || (id && id !== result.kitId))) throw Error();
        if (outputs) {
          const files = result.outputs;
          if (!object(files)) throw Error();
          pairs = Object.keys(files)
            .sort()
            .map((name) => {
              const file = files[name];
              if (!object(file) || !text(name)) throw Error();
              return [name, typeof file.size === "number" ? file.size + " bytes" : "Unavailable"];
            });
        } else pairs = project(h,result, readiness ? "ready reason" : "name isDefault offered");
      } else if (settings) {
        pairs = fleetSettings(one(await api.call(op, undefined, signal)).settings);
      } else {
        const answer = await api.query(op, detail && id ? { [detail[1]]: id } : undefined, signal, history.at(-1));
        if (answer.kind === "refused") return reset();
        if (answer.kind !== "rows") throw Error();
        next = answer.cursor;
        if (next && (!/^[A-Za-z0-9_-]{1,4096}$/.test(next) || history.includes(next))) throw Error();
        if (detail || op === "currentUser") {
          const row = one(answer);
          if (detail && detail[2].startsWith("id ") && text(row.id).split(":").pop() !== id) throw Error();
          pairs = project(h,row, personal ?? detail![2]);
        } else {
          pairs = answer.rows.map((r, i) => {
            const fields = project(h,r, personal!);
            return [
              fields.shift()?.[1] || "Entry " + (i + 1),
              fields.map(([k, v]) => k + " · " + v).join(" · ") || "—",
            ];
          });
        }
      }
      if (!(await permitted())) return reset();
      const size = 8;
      if (offset >= pairs.length) offset = Math.max(0, Math.floor((pairs.length - 1) / size) * size);
      const data = facts(pairs.slice(offset, offset + size));
      const actions = [back, refresh];
      if (offset || history.length > 1) actions.push(action("previous", "Previous"));
      if (next || pairs.length > offset + size) actions.push(action("next", "Next", true));
      h.draw(
        {
          id: "details",
          title: page.title,
          lead: pairs.length ? t.effect : "No entries available.",
          facts: data.facts,
          actions,
        },
        {},
        data.values,
        (a) => {
          if (!live() || busy) return;
          if (a === "back") return h.back();
          if (a === "refresh") {
            history.length = 1;
            offset = 0;
          } else if (a === "previous") {
            if (offset) offset -= size;
            else if (history.length > 1) {
              history.pop();
              offset = Infinity;
            } else return;
          } else if (a === "next") {
            if (offset + size < pairs.length) offset += size;
            else if (next) {
              history.push(next);
              offset = 0;
            } else return;
          } else return;
          h.draw({ id: "loading", title: "Loading", actions: [back] }, {}, {}, () => h.back());
          void read();
        },
      );
    } catch {
      failed();
    } finally {
      busy = false;
    }
  }
  await read();
  return true;
}

// Fleet's account settings: approved models by size, then the known limits.
// Intervals are in seconds. No other field of the answer is shown.
const limits = "perPerson perHour perAccount maxAttempts answerWithin maxWithin pollSeconds heartbeat lostAfter onlineFor headStart contentFor receiptsFor".split(" ");
function span(n: number) {
  for (const [unit, size] of [["day", 86400], ["hour", 3600], ["minute", 60]] as const)
    if (n >= size && n % size === 0) return n / size + " " + unit + (n === size ? "" : "s");
  return n + (n === 1 ? " second" : " seconds");
}
function fleetSettings(s: unknown): Pair[] {
  if (!object(s) || !object(s.models)) throw Error();
  const models = s.models;
  return [
    ...["small", "medium", "large"].map((k): Pair => {
      const list = models[k] ?? [];
      if (!Array.isArray(list) || !list.every((m) => text(m))) throw Error();
      return [title(k) + " models", list.join(", ") || "None"];
    }),
    ...limits.flatMap((k, i): Pair[] => {
      const n = s[k];
      if (n === undefined) return [];
      if (typeof n !== "number" || !Number.isSafeInteger(n) || n < 0) throw Error();
      return [[title(k), i < 4 ? String(n) : span(n)]];
    }),
  ];
}

// The HTTP port accepts exactly these self mutations. Nothing from a
// description can name a command, user, account, or additional argument.
export type SelfChange = "updateMyName" | "updateMyPreferences" | "clearMyAvatar";
function validateField(k: string, v: string) {
  if (typeof v !== "string" || /\p{Cc}/u.test(v)) return false;
  switch (k) {
    case "displayName":
      return !!v.trim() && [...v].length <= 160;
    case "firstName":
      return !!v.trim() && [...v].length <= 80;
    case "lastName":
      return [...v].length <= 80;
    case "notifications":
      return v === "yes" || v === "no";
    case "language":
      return !v || !!formats({language:v}).language;
    case "timezone":
      return !v || !!formats({timezone:v}).timezone;
    default:
      return false;
  }
}
function selfFields(op: SelfChange) {
  switch (op) {
    case "updateMyName":
      return ["firstName", "lastName", "displayName"];
    case "updateMyPreferences":
      return ["language", "notifications", "timezone"];
    case "clearMyAvatar":
      return [];
    default:
      throw Error();
  }
}
export function personalQuery(op: SelfChange, values: Args) {
  const fields = selfFields(op);
  if (Object.keys(values).length !== fields.length) throw Error();
  const body = fields.map((k) => {
    const value = values[k]!;
    if (!Object.hasOwn(values, k) || !validateField(k, value)) throw Error();
    return k + ": " + (k === "notifications" ? String(value === "yes") : JSON.stringify(value));
  });
  return "mutation " + op + "(" + body.join(", ") + ")";
}

// Reviewed changes that take no person input, only the selected record and
// fixed values. Each pins its app, record kind, operands, intents and receipt.
const completed = (r: Row) => r.ok === true;
const journeyStates: Row = { activate: "active", pause: "paused", archive: "archived" };
const changes = new Map<string, [string, string, string, string, string, (r: Row, a: Row, id: string) => boolean]>([
  ["fleetPause", ["fleet", "machine", "id/record paused/fixed/bool", "ok", "pause resume", completed]],
  ["fleetPrivate", ["fleet", "machine", "id/record", "ok", "private", completed]],
  ["fleetRevoke", ["fleet", "machine", "id/record", "ok", "revoke", completed]],
  ["fleetManageRevoke", ["fleet", "machine", "id/record", "ok", "revoke", completed]],
  [
    "campaignSetJourneyState",
    [
      "campaigns",
      "journey",
      "journeyId/record action/fixed expectedRevision/fixed/time",
      "journeyId status saved revision",
      "activate pause archive",
      (r, a, id) =>
        text(r.journeyId).split(":").pop() === id &&
        r.status === journeyStates[a.action as string] &&
        r.saved === true &&
        instant.test(text(r.revision)),
    ],
  ],
]);
const past: Args = {
  pause: "paused",
  resume: "resumed",
  private: "is private",
  revoke: "revoked",
  activate: "activated",
  archive: "archived",
};
function change(h: EditorHost, t: Task, page: Page, signal: AbortSignal, g: Guard) {
  const { api, target } = h;
  const reviewed = changes.get(t.operation);
  const id = target.record?.recordId;
  if (!reviewed || !id) return false;
  const [app, kind, sources, outputs, intents, receipt] = reviewed;
  const args: Row = {};
  for (const i of Array.isArray(t.inputs) ? t.inputs : []) args[i.name] = i.source === "record" ? id : i.value;
  if (
    h.offer.id !== app ||
    target.record!.recordType !== kind ||
    t.subject !== kind ||
    !!t.confirm !== (t.operation !== "fleetPause") ||
    !intents.split(" ").includes(t.intent) ||
    (args.action ?? t.intent) !== t.intent ||
    (args.paused ?? t.intent === "pause") !== (t.intent === "pause") ||
    !checked(t, "builtin", "one", outputs, sources)
  )
    return false;
  const label = target.recordLabel || id;
  const data = facts([[title(kind), label]]);
  let busy = false;
  const save = async () => {
    if (busy || !g.live()) return;
    busy = true;
    try {
      if (h.offline()) return g.failed("unsent");
      if (!(await g.permitted())) return g.reset();
      if (!g.live() || h.offline()) return g.failed("unsent");
      h.invalidate();
      const answer = await api.call(t.operation, args as Record<string, string | boolean>, signal);
      h.invalidate();
      if (!g.live()) return;
      if (answer.kind === "refused" || !(await h.authorized())) return g.reset();
      if (!receipt(one(answer), args, id)) return g.failed("unconfirmed");
      const { task, sensitive, ...parent } = target;
      // A revoked machine or archived journey leaves its record. Return to the list.
      h.exit(
        t.intent === "revoke" || t.intent === "archive" ? { app, subject: target.subject, list: target.list } : parent,
        label + " " + past[t.intent] + ".",
      );
    } catch {
      g.failed("unconfirmed");
    }
  };
  h.draw(
    {
      id: "review",
      title: page.title,
      lead: t.effect,
      facts: data.facts,
      actions: [back, action("confirm", "Confirm", true), action("cancel", "Cancel")],
    },
    {},
    data.values,
    (a) => {
      if (!busy) {
        if (a === "confirm") void save();
        else if (a === "back" || a === "cancel") h.back();
      }
    },
  );
  return true;
}

// Fleet's one hand-written step. The code is drawn once and never kept: not
// in history, a draft or the address. Returning starts again.
function pair(h: EditorHost, page: Page, signal: AbortSignal) {
  const live = () => !signal.aborted && h.live();
  const offered = async () => {
    if (!live() || !(await h.authorized()) || !live()) return false;
    const now = await h.describe();
    return (
      live() &&
      now?.id === "fleet" &&
      now.revision === h.offer.revision &&
      Array.isArray(now.workflows) &&
      now.workflows.some((w) => w.id === "fleet.pair")
    );
  };
  // Before a request, nothing was issued. After one, a code may exist.
  const failed = (sent: boolean) =>
    live() &&
    h.draw(
      {
        id: "problem",
        title: sent ? "The code did not arrive" : "No code was issued",
        lead: sent
          ? "A code may have been issued, replacing any earlier one. Get a new code before you pair the worker."
          : "You are offline, so nothing was sent. Get a code once you are back online.",
        actions: [back, action("code", "Get a code", true)],
      },
      {},
      {},
      (a) => (a === "code" ? void request() : h.back()),
    );
  let busy = false,
    sent = false;
  const request = async () => {
    if (busy || !live()) return;
    busy = true;
    sent = false;
    try {
      if (h.offline()) return failed(false);
      if (!(await offered())) return live() && h.reset();
      sent = true;
      const answer = await h.api.call("fleetPairCode", undefined, signal);
      if (!live()) return;
      if (answer.kind === "refused" || !(await h.authorized())) return live() && h.reset();
      if (!live()) return;
      const code = one(answer).code;
      if (typeof code !== "string" || !/^[A-Z2-7]{8}$/.test(code)) throw Error();
      h.draw(
        {
          id: "code",
          title: "Your pairing code",
          lead: "Enter this code at the worker's hidden prompt now. It works once and expires after 10 minutes. Never put it in shell history or a message.",
          facts: [{ id: "code", label: "Code", format: "code", note: "Eight characters: capital letters and the digits 2 to 7." }],
          actions: [action("done", "Done", true)],
        },
        {},
        { code },
        () => h.exit(),
      );
    } catch {
      failed(sent);
    } finally {
      busy = false;
    }
  };
  h.draw(
    {
      id: "pair",
      title: page.title,
      lead: "Get a code here, then enter it when the worker's setup asks for it. A code works once and expires after 10 minutes. Getting a new code replaces any earlier one.",
      actions: [back, action("code", "Get a code", true)],
    },
    {},
    {},
    (a) => {
      if (a === "code") void request();
      else if (a === "back" && !busy) h.back();
    },
  );
  return true;
}

type Guard = {
  permitted: () => Promise<boolean>;
  reset: () => void;
  live: () => boolean;
  failed: (how?: Failed) => void;
  accounts: () => Promise<ReturnType<typeof currentAccounts>>;
};
async function personalEditor(h: EditorHost, t: Task, signal: AbortSignal, g: Guard) {
  const { api, offer, drafts } = h;
  const op = t.operation;
  const switching = op === "accountSwitch";
  const name = op === "updateMyName",
    prefs = op === "updateMyPreferences",
    avatar = op === "clearMyAvatar";
  if (!name && !prefs && !avatar && !switching) return false;
  const who = offer.tasks.find((t) => t.operation === "currentUser");
  if (switching) {
    if (t.intent !== "switch" || !checked(t, "session", "one", "accountId setBy", "accountId/previous")) return false;
  } else {
    if (
      !who ||
      !checked(who, "query", "one", self.get("currentUser")!, "") ||
      t.channel !== "mutation" ||
      t.shape !== "one" ||
      t.adapter ||
      t.intent !== (avatar ? "remove" : "edit") ||
      (avatar && !t.confirm)
    )
      return false;
    const names = selfFields(op);
    if (
      t.inputs?.length !== names.length ||
      !names.every((name) =>
        t.inputs!.some(
          (i) =>
            i.name === name &&
            i.source === "input" &&
            i.type === (name === "notifications" ? "bool" : "string") &&
            i.required === (name === "firstName" || name === "displayName") &&
            i.value === undefined,
        ),
      ) ||
      t.outputs?.join(" ") !== (prefs ? "preferences" : avatar ? "avatar" : "firstName lastName displayName")
    )
      return false;
  }
  const current = async () => {
    if (switching) {
      const { accounts: list, id } = await g.accounts();
      return {
        initial: { accountId: h.switchTo ?? "" } as Args,
        choices: list
          .filter((r) => r.accountId !== id)
          .map((r) => ({ id: String(r.accountId), label: text(r.name) || String(r.accountId) })),
        account: id,
      };
    }
    const row = one(await api.query("currentUser", undefined, signal));
    const values = object(row.preferences) ? row.preferences : {};
    const initial: Args = prefs
      ? {
          language: text(values.language),
          notifications: typeof values.notifications === "boolean" ? (values.notifications ? "yes" : "no") : "",
          timezone: text(values.timezone),
        }
      : name
        ? { firstName: text(row.firstName), lastName: text(row.lastName), displayName: text(row.displayName) }
        : {};
    return { initial, choices: [], account: "" };
  };
  const selfOp: SelfChange | undefined = switching ? undefined : op;
  const state = await current();
  if (!(await g.permitted()) || (switching && !state.choices.length)) {
    g.reset();
    return true;
  }
  const version = JSON.stringify(state);
  const key = "self/" + t.id;
  let draft = drafts.get(key);
  if (!draft || draft.version !== version) {
    drafts.delete(key);
    if (h.review) {
      g.reset();
      return true;
    }
    draft = { id: key, version, original: state.initial, values: { ...state.initial } };
    drafts.set(key, draft);
  }
  const d = draft;
  if (h.review && d.review !== h.review) {
    g.reset();
    return true;
  }
  const review = !!h.review || avatar;
  const fields: Field[] = (t.inputs ?? []).map((i) => {
    const options =
      i.name === "notifications"
        ? [
            { id: "yes", label: "On" },
            { id: "no", label: "Off" },
          ]
        : switching
          ? state.choices
          : undefined;
    return {
      id: i.name,
      label: switching ? "Account" : title(i.name),
      kind: options ? "choice" : "text",
      required: i.required || !!options,
      hint: i.description,
      options,
      autofill: "off",
    };
  });
  const normalize = (v: Args) => Object.fromEntries(fields.map((f) => [f.id, (v[f.id] ?? "").trim()]));
  const data = facts(
    fields.map((f) => [f.label, f.options?.find((o) => o.id === d.values[f.id])?.label ?? (d.values[f.id] || "Clear")]),
  );
  function end() {
    drafts.delete(key);
    h.exit();
  }
  async function confirm() {
    if (d.pending || !g.live()) return;
    d.pending = true;
    try {
      if (h.offline()) return g.failed("unsent");
      if (!(await g.permitted()) || version !== JSON.stringify(await current()) || !(await g.permitted()))
        return g.reset();
      if (!g.live() || h.offline()) return g.failed("unsent");
      if (switching && !state.choices.some((c) => c.id === d.values.accountId)) return g.reset();
      if (!switching && !api.changeSelf) throw Error();
      drafts.delete(key);
      h.invalidate();
      const response = switching
        ? await api.call("accountSwitch", { accountId: d.values.accountId! }, signal)
        : await api.changeSelf!(selfOp!, d.values, signal);
      if (!g.live()) return;
      if (switching) {
        // The switch can commit before an interrupted reply. Always clear
        // the old navigation, drafts and projections and resolve Home again.
        h.reset();
        return;
      }
      if (response.kind === "refused") return g.reset();
      if (response.kind !== "rows") return g.failed("unconfirmed");
      if (!(await g.permitted())) return g.reset();
      const fresh = one(await api.query("currentUser", undefined, signal));
      const result = prefs ? (object(fresh.preferences) ? fresh.preferences : {}) : fresh;
      if (
        avatar
          ? !!fresh.avatar
          : Object.keys(d.values).some((k) =>
              k === "notifications" ? result[k] !== (d.values[k] === "yes") : text(result[k]) !== d.values[k],
            )
      )
        return g.failed("unconfirmed");
      if (!(await g.permitted())) return g.reset();
      if (prefs) h.visit?.profile(result);
      h.draw(
        { id: "saved", title: "Changes saved", lead: "Your personal settings have been updated.", actions: [back] },
        {},
        {},
        end,
      );
    } catch {
      if (switching) g.reset();
      else g.failed("unconfirmed");
    } finally {
      d.pending = false;
    }
  }
  // An address of another of the person's accounts names the account it asks for.
  const asked = state.choices.find((c) => c.id === h.switchTo)?.label;
  const draw = h.draw(
    {
      id: review ? "review" : "edit",
      title: review ? "Review changes" : switching ? "Switch account" : prefs ? "Personal preferences" : "Edit name",
      lead: asked ? "The page you opened belongs to " + asked + ". Switch to that account to open it." : t.effect,
      fields: review ? undefined : fields,
      facts: review ? data.facts : undefined,
      actions: [
        back,
        action(review ? "confirm" : "review", review ? "Confirm" : "Review", true),
        action("cancel", "Cancel"),
      ],
    },
    review ? {} : d.values,
    review ? data.values : {},
    (a, v) => {
      if (!g.live() || d.pending || drafts.get(key) !== d) return;
      if (a === "back") return h.back();
      if (a === "cancel") return end();
      if (review) {
        if (a === "confirm") void confirm();
        return;
      }
      if (a !== "review") return;
      d.values = normalize(v);
      const errors = h.validate(fields, d.values);
      if (!switching)
        for (const f of fields) {
          const value = d.values[f.id]!;
          if (!validateField(f.id, value))
            errors.set(
              f.id,
              f.id === "timezone"
                ? "Use a time zone such as America/Denver."
                : f.id === "language"
                  ? "Use a language tag such as en-US."
                  : "Check this value and its length.",
            );
        }
      if (errors.size) return draw.fieldErrors?.(errors);
      d.review = crypto.randomUUID();
      h.next(d.review);
    },
    review
      ? undefined
      : (v) => {
          if (drafts.get(key) === d) d.values = normalize(v);
        },
  );
  return true;
}

// Protected routes are instructions for a separately authorized workflow.
// The key, address, document or proof always belongs to its handler.
const handoffs = new Map<string, string>([
  [
    "identity.sessions",
    "This interface cannot end your other sessions yet. Sign out ends this one. View your current sessions or session history in Identity.",
  ],
  [
    "identity.passkeys",
    "To add a passkey, open an enrolment link from an administrator. This interface cannot rename or remove a passkey yet. View your registered passkeys in Identity.",
  ],
  ["identity.badges", "This interface cannot issue or revoke a badge yet. The badge list shows labels and status."],
  [
    "identity.personalTokens",
    "This interface cannot issue or revoke personal tokens yet. Personal tokens lists labels and usage without showing token values.",
  ],
  ["identity.activity", "This interface cannot show your sign-in activity yet. Sessions lists your current sign-ins."],
  [
    "identity.avatar",
    "This interface cannot upload a profile photo yet. Remove an existing photo under Profile photo.",
  ],
  ["identity.privacy", "This interface cannot request a data export or schedule account deletion yet."],
  ["identity.admission", "This interface cannot review access requests yet."],
  ["identity.invitations", "This interface cannot review invitations to join yet. Owners see pending owner invitations under Ownership."],
  ["identity.directory", "This interface cannot review or change people's details yet."],
  ["identity.audit", "This interface cannot show the security audit log yet. No audit entries are copied here."],
  ["identity.revocation", "This interface cannot review or revoke another person's sessions or tokens yet."],
  ["identity.groups", "This interface cannot review or change group membership yet."],
  [
    "identity.accounts",
    "This interface cannot create, change or archive accounts yet. To change the account you are working in, go to Account.",
  ],
  ["identity.configuration", "This interface cannot review or change instance settings or client registrations yet."],
  ["identity.machines", "This interface cannot review, issue or revoke node tokens yet. To disconnect a Fleet machine, use Fleet."],
  ["branding.createKit", "This interface cannot create a brand kit yet."],
  ["branding.editKit", "This interface cannot edit a brand kit or its palette yet."],
  ["branding.assets", "This interface cannot upload or remove brand assets yet."],
  ["branding.downloads", "Review available outputs for this kit. This interface cannot download the files yet."],
  [
    "email.connection",
    "Use os-deploy email-connection as the Instance Owner, and os-deploy email-feedback or os-deploy email-feedback-clear for delivery reports. Supply the key and the feedback secret through the operator tool’s protected environment. Never paste them into this page.",
  ],
  [
    "pipelines.credentials",
    "Use os-deploy credential to save a personal connection, and os-deploy credential-revoke with the ID it printed to revoke it. Keep that ID: this interface cannot show it again. Registration shows only your own saved connections.",
  ],
  [
    "pipelines.registration",
    "Open website sources to review an eligible repository, or use os-deploy register with your own connection. Registration and deployment have separate permissions.",
  ],
  ["wholesale.intake", "Use os-deploy wholesale-settings to configure intake for the current website and store."],
  [
    "wholesale.reveal",
    "Use os-deploy wholesale-application to request a single protected field. This creates an audit record.",
  ],
  ["campaigns.linkKeys", "Use os-deploy email-link-key for protected key management."],
  [
    "campaigns.retry",
    "Use os-deploy email-retry to start a journey's failed runs again. os-deploy email-status shows how many have failed.",
  ],
  ["campaigns.newsletter", "Use os-deploy newsletter and os-deploy email-links to configure the website, consent and link host."],
  ["campaigns.migration", "Use os-deploy email-move with a private input file and review the dry run before import."],
  [
    "campaigns.journeyEditor",
    "Use os-deploy email-apply to save a journey's trigger and steps from its file. It never turns a journey on.",
  ],
  [
    "campaigns.enrollments",
    "This interface cannot list a journey's individual runs yet. Count all its runs from the journey's actions, or see counts by state with os-deploy email-status.",
  ],
  ["campaigns.templateHistory", "This interface shows only a template's current revision. It cannot show an earlier one yet."],
  ["deployables.preview", "Use os-deploy sandbox for a private preview of this website."],
  [
    "deployables.registration",
    "Open the Deployables page and choose Repositories to add one. Registration does not build or publish a website.",
  ],
  [
    "deployables.domainGuidance",
    "While a domain awaits DNS or verification, Domains and verification shows the ownership record's name and the routing targets to people who manage the domains of a website that is not archived. Use os-deploy domain with the domain's ID for the ownership value to publish.",
  ],
  [
    "deployables.storeSetup",
    "Use os-deploy store or os-deploy sandbox-store as the Instance Owner. Supply credentials only through the protected operator environment.",
  ],
  [
    "deployables.storeOverrides",
    "This interface cannot change per-store settings yet, and no command does either. To change the website's own production or sandbox settings, use Application settings.",
  ],
  [
    "fleet.share",
    "This interface cannot choose who may use this machine yet. If it is shared, you can end sharing under Changes with consequences.",
  ],
]);
