// The sign-in node over HTTP, from a page that may be on another address.
// Every call carries the browser's cookies; the session lives in them, and
// the page keeps only the access token, in memory.
import type { Challenge, IdentityPort, Result, Session } from "../ports";

/** How long a call may take before it is unreachable, in milliseconds. */
export const DEFAULT_TIMEOUT_MS = 30_000;

/** The name of the lock a refresh is made under, the same in every tab. */
const REFRESH_LOCK = "memql-interface-refresh";

/**
 * Runs one piece of work at a time under a name, across the browser's tabs.
 * The sign-in node takes a replaced refresh value for a short while only, so
 * two tabs must not refresh at once. A request whose signal aborts before the
 * lock is given rejects.
 */
export interface RefreshLocks {
  request<T>(name: string, run: () => Promise<T>, signal?: AbortSignal): Promise<T>;
}

/** The port, with the timeout it was made with. */
export interface HttpIdentity extends IdentityPort {
  readonly timeoutMs: number;
}

type Body = Record<string, unknown>;

const UNREACHABLE = { ok: false, failure: { kind: "unreachable" } } as const;

/** The browser's own locks, when it has them. */
function browserLocks(): RefreshLocks | null {
  if (typeof navigator === "undefined" || !navigator.locks) return null;
  const manager = navigator.locks;
  return {
    request: (name, run, signal) => (signal ? manager.request(name, { signal }, () => run()) : manager.request(name, () => run())),
  };
}

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

/** The value when it is a time as the sign-in node writes one, and not its empty one (the year 1), else undefined. */
function time(value: unknown): string | undefined {
  const at = text(value);
  return /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,9})?(Z|[+-]\d\d:\d\d)$/.test(at) && Date.parse(at) > 0 ? at : undefined;
}

/**
 * The person an access token names (its claim sub), else undefined. The token
 * is not checked here: that is for whoever takes it.
 */
function personOf(token: string): string | undefined {
  try {
    const claims = JSON.parse(atob(token.split(".")[1]!.replace(/-/g, "+").replace(/_/g, "/"))) as Body;
    return text(claims["sub"]) || undefined;
  } catch {
    return undefined;
  }
}

function server<T>(status: number): Result<T> {
  return { ok: false, failure: { kind: "refused", status, code: "server", reference: "" } };
}

export function httpIdentity(
  base: string,
  options?: { firstOwner?: boolean; oneOwner?: boolean; timeoutMs?: number; locks?: RefreshLocks | null },
): HttpIdentity {
  const timeoutMs = options?.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  const locks = options?.locks === undefined ? browserLocks() : options.locks;

  /**
   * Posts to the path and reads the answer: its JSON body when it is ok, the
   * refusal it names when it is not. A body is sent as JSON; a call with none
   * sends no Content-Type, and so needs no preflight. The call ends at the
   * time limit counted from now or, when a signal is given, when it aborts.
   */
  async function post(path: string, body?: unknown, authorization?: string, signal?: AbortSignal): Promise<Result<Body | null>> {
    const headers: Record<string, string> = {};
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (authorization !== undefined) headers["Authorization"] = authorization;
    const controller = new AbortController();
    const timer = signal ? undefined : setTimeout(() => controller.abort(), path === "/auth/email/methods" ? Math.min(timeoutMs, 2000) : timeoutMs);
    const ending = signal ?? controller.signal;
    try {
      let response: Response;
      try {
        response = await fetch(base + path, {
          method: "POST",
          redirect: "error",
          credentials: "include",
          headers,
          body: body === undefined ? undefined : JSON.stringify(body),
          signal: ending,
        });
      } catch {
        return UNREACHABLE;
      }
      if (response.ok && response.status === 204) return { ok: true, value: null };
      let answer: unknown;
      try {
        answer = await response.json();
      } catch {
        return ending.aborted ? UNREACHABLE : server(response.status);
      }
      if (typeof answer !== "object" || answer === null || Array.isArray(answer)) return server(response.status);
      const read = answer as Body;
      if (!response.ok) {
        return {
          ok: false,
          failure: {
            kind: "refused",
            status: response.status,
            code: text(read["errorCode"]) || text(read["error"]),
            reference: text(read["errorId"]),
          },
        };
      }
      return { ok: true, value: read };
    } finally {
      clearTimeout(timer);
    }
  }

  /** A begun ceremony from a begin's answer, whose options are under the key. */
  async function begin(path: string, key: string, body: unknown, authorization?: string): Promise<Result<Challenge>> {
    const result = await post(path, body, authorization);
    if (!result.ok) return result;
    const challengeId = text(result.value?.["challengeId"]);
    const options = result.value?.[key] as Body | undefined;
    if (!challengeId || typeof options !== "object" || options === null || !("publicKey" in options)) {
      return server(200);
    }
    return { ok: true, value: { challengeId, publicKey: options["publicKey"] } };
  }

  async function refreshWithin(signal: AbortSignal): Promise<Result<Session>> {
    const result = await post("/auth/refresh", undefined, undefined, signal);
    if (!result.ok) return result;
    const accessToken = text(result.value?.["access_token"]);
    const expiresIn = result.value?.["expires_in"];
    if (!accessToken || typeof expiresIn !== "number") return server(200);
    const earlierAccessEndedAt = time(result.value?.["earlier_access_ended_at"]);
    const person = personOf(accessToken);
    return { ok: true, value: { accessToken, expiresIn, ...(earlierAccessEndedAt ? { earlierAccessEndedAt } : {}), ...(person ? { person } : {}) } };
  }

  const team = async (path: string, body: Record<string, unknown>, token?: string): Promise<Result<Body>> => {
    const result = await post("/auth/" + path, body, token ? "Bearer " + token : undefined);
    if (!result.ok) return result;
    return result.value ? { ok: true, value: result.value } : server(200);
  };

  return {
    ...(options?.oneOwner ? { oneOwner: true, team } : {}),
    ...(options?.firstOwner
      ? {
          ownership: (body: Record<string, unknown>, token?: string) => team("ownership", body, token),
          firstOwner: async (op: string, body: Record<string, string> = {}) => {
            const r = await post("/setup/first/" + op, body);
            if (r.ok) return text(r.value?.["state"]) || "error";
            // The status is read, never refused: any other answer is not Identity's.
            if (r.failure.kind === "refused" && op !== "status") {
              if (r.failure.status === 400) return "check";
              if (r.failure.status === 429) return "busy";
              if (r.failure.status === 403) return "expired";
            }
            return "error";
          },
        }
      : {}),
    async generateEmailCode(token) {
      const r = await post("/auth/email/generate", {token});
      if (!r.ok) return r;
      const code = text(r.value?.["code"]), seconds = r.value?.["seconds"];
      if (!/^[0-9]{8}$/.test(code) || typeof seconds !== "number" || !Number.isInteger(seconds) || seconds < 1 || seconds > 300) return server(200);
      return {ok:true, value:{code,seconds}};
    },
    async email(op, input, path) {
      const body = op === "request" ? {email: input, path} : op === "complete" ? {token: input} : op === "redeem" ? {code:input} : {};
      const result = await post("/auth/email/" + op, body);
      if (!result.ok) return result;
      if (op === "methods" && result.value?.["email"] === true && result.value["transfer"] === true) {
        return {ok:true, value:{transfer:true, pending:result.value["pending"] === true}};
      }
      return {ok: true, value: op === "methods" ? result.value?.["email"] === true : result.value === null};
    },
    timeoutMs,
    loginBegin: () => begin("/auth/webauthn/login/begin", "requestOptions", { firstParty: true }),
    async loginFinish(challengeId, credential) {
      const result = await post("/auth/webauthn/login/finish", { challengeId, credential });
      if (!result.ok) return result;
      return { ok: true, value: { redirectTo: text(result.value?.["redirectTo"]) } };
    },
    registerBegin: (authorization, label) =>
      begin("/auth/webauthn/register/begin", "creationOptions", { label }, authorization),
    async registerFinish(authorization, challengeId, label, credential) {
      const result = await post("/auth/webauthn/register/finish", { challengeId, label, credential }, authorization);
      if (!result.ok) return result;
      return { ok: true, value: { label: text(result.value?.["label"]) || label } };
    },
    /**
     * Continues the session. Its time limit counts from this call, the wait
     * for the lock included; a lock that is not given in time, or refuses,
     * ends as unreachable. It never rejects.
     */
    async refresh() {
      const controller = new AbortController();
      const timer = setTimeout(() => controller.abort(), timeoutMs);
      const run = () => refreshWithin(controller.signal);
      try {
        return await (locks ? locks.request(REFRESH_LOCK, run, controller.signal) : run());
      } catch {
        return UNREACHABLE;
      } finally {
        clearTimeout(timer);
      }
    },
    async logout() {
      const result = await post("/auth/logout");
      return result.ok ? { ok: true, value: null } : result;
    },
  };
}
