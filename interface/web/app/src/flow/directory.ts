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

function checked(t: Task, channel: string, shape: string, outputs: string, sources: string) {
  const expected = sources ? sources.split(" ") : [];
  const fields = t.inputs ?? [];
  return (
    !t.adapter &&
    t.channel === channel &&
    t.shape === shape &&
    Array.isArray(t.outputs) &&
    [...t.outputs].sort().join(" ") === outputs.split(" ").sort().join(" ") &&
    Array.isArray(fields) &&
    fields.length === expected.length &&
    expected.every((s) =>
      fields.some(
        (i) =>
          i.type === "string" &&
          typeof i.required === "boolean" &&
          i.name + "/" + i.source === s &&
          (i.source === "fixed" ? identifier(i.value) : i.value === undefined),
      ),
    )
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
const campaign = new Map<string, [string, string, string]>([
  ["audienceById", ["audience", "audienceId", "id name description status confirmation"]],
  ["templateById", ["template", "templateId", "id name status purpose createdAt"]],
  ["senderIdentityById", ["sender", "senderIdentityId", "id address fromName replyTo status"]],
  ["journeyById", ["journey", "journeyId", "id name description status createdAt"]],
  ["audienceRosterSize", ["audience", "audienceId", "count atLeast"]],
  ["audienceSubscriberCount", ["audience", "audienceId", "count atLeast"]],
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
  function failed(writing = false) {
    if (!live()) return;
    h.draw(
      {
        id: "problem",
        title: writing ? "Check the current result" : "This information is unavailable",
        lead: writing
          ? "The change could not be confirmed. Check its current state before trying again."
          : "Try again or go back to see your current access.",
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
        if (h.offline()) return failed();
        const now = await account();
        if (now.accountId !== scope.accountId || !(await permitted())) return reset();
        if (!live() || h.offline()) return failed();
        h.invalidate();
        const answer = await api.call(op, { ...scope, kitId: id, [key]: expected }, signal);
        h.invalidate();
        if (!live()) return;
        if (answer.kind === "refused" || !(await h.authorized())) return reset();
        const row = one(answer);
        if (row.kitId !== id || (select ? row.isDefault !== true : row.status !== "archived")) return failed(true);
        const { task, sensitive, ...parent } = target;
        h.exit(
          select ? parent : { app, subject: target.subject, list: target.list },
          select ? "Default kit changed." : "Kit archived.",
        );
      } catch {
        failed(true);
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
      (detail && detail[0] === record?.recordType && checked(t, "query", "one", detail[2], detail[1] + "/record")) ||
      (readiness && checked(t, "builtin", "one", "ready reason", accountArg))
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

type Guard = {
  permitted: () => Promise<boolean>;
  reset: () => void;
  live: () => boolean;
  failed: (write?: boolean) => void;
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
        initial: { accountId: "" } as Args,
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
      if (h.offline()) return g.failed();
      if (!(await g.permitted()) || version !== JSON.stringify(await current()) || !(await g.permitted()))
        return g.reset();
      if (!g.live() || h.offline()) return g.failed();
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
      if (response.kind !== "rows") return g.failed(true);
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
        return g.failed(true);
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
      else g.failed(true);
    } finally {
      d.pending = false;
    }
  }
  const draw = h.draw(
    {
      id: review ? "review" : "edit",
      title: review ? "Review changes" : switching ? "Switch account" : prefs ? "Personal preferences" : "Edit name",
      lead: t.effect,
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
    "Use Identity session management to end a session. View your current sessions or session history in Identity.",
  ],
  [
    "identity.passkeys",
    "Use the Identity passkey ceremony to add, rename or remove a passkey. View your registered passkeys in Identity.",
  ],
  [
    "identity.badges",
    "Use the Identity badge ceremony to issue or revoke a badge. The badge list shows labels and status.",
  ],
  [
    "identity.personalTokens",
    "Issue and revoke personal tokens through Identity. Personal tokens lists labels and usage without showing token values.",
  ],
  [
    "identity.activity",
    "Use the signed-in activity handler for your own history. The Sessions page lists current sign-ins.",
  ],
  [
    "identity.avatar",
    "Upload and crop the image through the protected Identity photo handler. Remove an existing photo under Profile photo.",
  ],
  [
    "identity.privacy",
    "Request a data export or review account deletion through the private Identity account handler.",
  ],
  [
    "identity.admission",
    "Use Identity access administration to review pending requests. Each decision requires a fresh operator check.",
  ],
  ["identity.invitations", "Use Identity invitation administration to check recipients and pending invitations."],
  ["identity.directory", "Use Identity directory administration to review people and change their details."],
  [
    "identity.audit",
    "Use the protected audit log in Identity to review security activity. No audit entries are copied here.",
  ],
  ["identity.revocation", "Use Identity session administration to review revocation for another person."],
  ["identity.groups", "Use Identity group administration to review account memberships before changing them."],
  [
    "identity.accounts",
    "Use the administrative account handler in Identity. To change the account you are working in, go to Account.",
  ],
  ["identity.configuration", "Use the owner's configuration handler for instance settings and client registrations."],
  ["identity.machines", "Use the protected machine identity handler to review, issue or revoke machine credentials."],
  ["branding.createKit", "Use the brand kit editor to supply the name and both light and dark palettes."],
  ["branding.editKit", "Use the brand kit editor to update the selected kit and its palette at the current revision."],
  [
    "branding.assets",
    "Use the protected brand asset handler for the selected kit. Review the current revision before uploading or removing a file.",
  ],
  [
    "branding.downloads",
    "Review available outputs for this kit. Use the protected download handler for the file itself.",
  ],
  [
    "email.connection",
    "Use os-deploy email-connection as the Instance Owner. Supply the key through the operator tool’s protected environment. Never paste it into this page.",
  ],
  [
    "pipelines.credentials",
    "Use os-deploy credential to save a personal connection. The source credential handler can revoke it. Registration shows only your own saved connections.",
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
  ["campaigns.retry", "Use os-deploy email-retry after reviewing the failed enrollments."],
  ["campaigns.newsletter", "Use os-deploy newsletter and email-links to configure the website, consent and link host."],
  ["campaigns.migration", "Use os-deploy email-move with a private input file and review the dry run before import."],
  ["deployables.preview", "Use os-deploy sandbox for a private preview of this website."],
  [
    "deployables.storeSetup",
    "Use os-deploy store or sandbox-store as the Instance Owner. Supply credentials only through the protected operator environment.",
  ],
  ["deployables.storeOverrides", "Use os-deploy settings or sandbox-settings for the selected website."],
]);
