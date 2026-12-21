// Each workspace screen has one address and each address one screen:
//
//   /apps/<app>[/<kind or page> | /<kind>/<record>][/~<view>][/<action>][/~explain]?account=<id>
//
// Only identifiers go in an address: never typed text, a record's name, a
// token or an email address. A kind or page is named by its identifier in
// the app's answer, which never has a dot or a leading tilde. A view is one
// of the marks below. An action is a task's or a protected workflow's
// identifier, and always has a dot, so each segment says what it is. A
// kind's list is the kind's own screen, and is never named. The account is
// the one the screen belongs to. Home's address is /.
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
const tail = (account: string) => "?account=" + encodeURIComponent(account);

/** The address of the screen of the target, in the account. */
export function addressOf(t: Target, account: string): string {
  const r = t.record;
  if (t.place && !id.test(t.place)) return addressOf({ app: t.app }, account);
  if (r && (secretKinds.includes(r.recordType) || !id.test(r.recordType) || !id.test(r.recordId)))
    return addressOf({ app: t.app, place: t.place, list: t.list }, account);
  const s = [encodeURIComponent(t.app)];
  if (r) s.push(r.recordType, r.recordId);
  else if (t.place) s.push(t.place);
  for (const [k, w] of marks) if (t[k]) s.push("~" + w);
  if (t.task) s.push(encodeURIComponent(t.task));
  if (t.explain) s.push("~explain");
  return "/apps/" + s.join("/") + tail(account);
}

/**
 * The screen at the path and query: Home, with no target, at /apps; else the
 * target and the account the address names. Whether a place is a kind or a
 * page, and which list a kind is drawn from, the app's answer says. A path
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
    if (id.test(at())) {
      t.place = s[i++]!;
      if (id.test(at())) t.record = { recordType: t.place, recordId: s[i++]! };
    }
    for (const [k, w] of marks) if (at() === "~" + w) (t[k] = true), i++;
    if (at().includes(".")) t.task = decodeURIComponent(s[i++]!);
    if (at() === "~explain") (t.explain = true), i++;
    const alone = t.compare || t.ownership || t.measurement;
    const where = t.place;
    if (
      i !== s.length ||
      (alone && i !== 4) ||
      (t.ownership && t.app !== "identity") ||
      (t.measurement && t.app !== "interface") ||
      (t.protected && (t.sensitive || (where && !t.record))) ||
      (t.sensitive && !where) ||
      (t.task && !where && !t.protected) ||
      // Without an action, only a kind's list is explained: its screen's own.
      (t.explain && !t.task && (!where || t.record || t.sensitive)) ||
      addressOf(t, account) !== path + tail(account)
    )
      return;
    return { target: t, account };
  } catch {
    return;
  }
}

/**
 * The screen above the target's: its group, record, kind or page, or app;
 * Home above an app. A kind's screens keep the list the kind is drawn from.
 */
export function parentOf(t: Target): Target | undefined {
  if (t.ownership || t.compare) return { app: t.app };
  const p = { ...t };
  for (const k of ["explain", "task", "sensitive", "protected", "record", "place"] as const)
    if (p[k]) {
      delete p[k];
      if (k === "record") delete p.recordLabel;
      if (k === "place") delete p.list;
      return p;
    }
}

/**
 * The session's account, its name when it has one, and the person's own
 * accounts, as myAccounts gives them. An answer that is not one row, or whose
 * session is not among the accounts, fails.
 */
export async function accountsOf(api: ApiPort, signal?: AbortSignal): Promise<{ session: string; ids: string[]; name?: string }> {
  const r = await api.call("myAccounts", undefined, signal);
  const row = r.kind === "rows" && r.rows.length === 1 ? r.rows[0] : undefined;
  const list = row?.["accounts"];
  const accounts = (Array.isArray(list) ? list : []) as ({ accountId?: unknown; name?: unknown } | null)[];
  const ids = accounts.map((a) => a?.accountId);
  const session = row?.["sessionAccountId"];
  if (!ids.every((x) => typeof x === "string" && /^[\w.-]{1,128}$/.test(x)) || !ids.includes(session)) throw Error();
  const name = accounts[ids.indexOf(session)]?.name;
  return { session: session as string, ids: ids as string[], name: typeof name === "string" && name.trim() ? name : undefined };
}
