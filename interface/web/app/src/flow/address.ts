// Each workspace screen has one address and each address one screen:
//
//   /apps/<app>[/<subject> | /<kind>/<record>][/~<view>][/<action>][/~explain]?account=<id>
//
// Only identifiers go in an address: never typed text, a record's name, a
// token or an email address. A view is one of the marks below. An action is
// a task's or a protected workflow's identifier, and always has a dot; a
// subject never shows one, nor a leading tilde, so each segment says what it
// is. The account is the one the screen belongs to. Home's address is /.
import type { ApiPort } from "../ports";
import type { Target } from "./destinations";

/**
 * Kinds of record whose identifier is itself a secret: an invitation, a
 * pairing code, a one-use setup or exchange value, a token. Such a record has
 * no address of its own, and its screens keep their parent's. Discovery offers
 * no task whose input is marked secret or redacted, so those never have a
 * screen at all.
 */
export const secretKinds: readonly string[] = ["invitation", "pairing", "code", "setup", "exchange", "token"];

const id = /^[\w-]{1,128}$/;
const marks = [
  ["compare", "compare"],
  ["ownership", "ownership"],
  ["measurement", "measurement"],
  ["sensitive", "consequences"],
  ["protected", "protected"],
] as const;
const subject = (s: string) => encodeURIComponent(s).replace(/\./g, "%2E").replace(/~/g, "%7E");
const tail = (account: string) => "?account=" + encodeURIComponent(account);

/** The address of the screen of the target, in the account. */
export function addressOf(t: Target, account: string): string {
  const r = t.record;
  if (r && (secretKinds.includes(r.recordType) || !id.test(r.recordType) || !id.test(r.recordId)))
    return addressOf({ app: t.app, subject: t.subject, list: t.list }, account);
  const s = [encodeURIComponent(t.app)];
  if (r) s.push(r.recordType, r.recordId);
  else if (t.subject) s.push(subject(t.subject));
  for (const [k, w] of marks) if (t[k]) s.push("~" + w);
  const action = t.task ?? (r ? undefined : t.list);
  if (action) s.push(encodeURIComponent(action));
  if (t.explain) s.push("~explain");
  return "/apps/" + s.join("/") + tail(account);
}

/**
 * The screen at the path and query: Home, with no target, at /apps; else the
 * target and the account the address names. A record names its kind, and an
 * action of a subject can be a list: what offers them resolves each. A path
 * that is not exactly an address of a screen has none.
 */
export function screenAt(path: string, search = ""): { target?: Target; account: string } | undefined {
  try {
    const account = new URLSearchParams(search).get("account") ?? "";
    if (path === "/apps" || path === "/apps/") return { account };
    const s = path.split("/");
    if (s[0] || s[1] !== "apps" || !account || !id.test(s[2] ?? "")) return;
    const t: Target = { app: s[2]! };
    let i = 3;
    const at = () => s[i] ?? "";
    if (id.test(at()) && id.test(s[i + 1] ?? "")) {
      t.record = { recordType: s[i]!, recordId: s[i + 1]! };
      i += 2;
    } else if (at() && !at().includes(".") && at()[0] !== "~") t.subject = decodeURIComponent(s[i++]!);
    for (const [k, w] of marks) if (at() === "~" + w) (t[k] = true), i++;
    if (at().includes(".")) t.task = decodeURIComponent(s[i++]!);
    if (at() === "~explain") (t.explain = true), i++;
    const alone = t.compare || t.ownership || t.measurement;
    const where = t.subject || t.record;
    if (
      i !== s.length ||
      (alone && i !== 4) ||
      (t.ownership && t.app !== "identity") ||
      (t.measurement && t.app !== "interface") ||
      (t.protected && (t.sensitive || (t.subject && !t.record))) ||
      (t.sensitive && !where) ||
      (t.task && !where && !t.protected) ||
      (t.explain && !t.task) ||
      addressOf(t, account) !== path + tail(account)
    )
      return;
    return { target: t, account };
  } catch {
    return;
  }
}

/** The screen above the target's: its group, record, list, subject or app; Home above an app. */
export function parentOf(t: Target): Target | undefined {
  if (t.ownership || t.compare) return { app: t.app };
  const p = { ...t };
  for (const k of ["explain", "task", "sensitive", "protected", "record", "list", "subject"] as const)
    if (p[k]) {
      delete p[k];
      if (k === "record") delete p.recordLabel;
      return p;
    }
}

/**
 * The session's account and the person's own, as myAccounts gives them. An
 * answer that is not one row, or whose session is not among the accounts,
 * fails.
 */
export async function accountsOf(api: ApiPort, signal?: AbortSignal): Promise<{ session: string; ids: string[] }> {
  const r = await api.call("myAccounts", undefined, signal);
  const row = r.kind === "rows" && r.rows.length === 1 ? r.rows[0] : undefined;
  const list = row?.["accounts"];
  const ids = Array.isArray(list) ? list.map((a) => (a as { accountId?: unknown } | null)?.accountId) : [];
  const session = row?.["sessionAccountId"];
  if (!ids.every((x) => typeof x === "string" && /^[\w.-]{1,128}$/.test(x)) || !ids.includes(session)) throw Error();
  return { session: session as string, ids: ids as string[] };
}
