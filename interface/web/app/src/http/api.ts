// The instance's API over HTTP, as the signed-in person: one POST of a call's
// text with the access token, never the browser's cookies. The text is put
// together from restricted names and values. A welcome's taste and picks
// and validated search or action fields are quoted as JSON strings. Anything else
// is refused before a request is made. The answers' shapes are those the API was
// seen to give (research r6, section B4).
import apps from "memql:routes";
import { actionValues } from "../flow/forms";
import { repositoryURL } from "../repository";
import { searchText, searchCursor } from "../search";
import { PROTOCOL_CODES, type ApiOutcome, type ApiPort, type ProtocolCode, type Result } from "../ports";

/** How long a call may take before it is unreachable, in milliseconds. */
export const API_TIMEOUT_MS = 30_000;

// Continuations travel separately from operands and are never displayed.
const validCursor = (s: unknown): s is string => typeof s === "string" && /^[A-Za-z0-9_-]{1,4096}$/.test(s);
/** An operation's name, or an argument's. */
const NAME = /^[a-zA-Z][a-zA-Z0-9]{0,63}$/;
/** The longest plain text value a call may carry. */
export const MOST_TEXT = 128;
/** A text value: what an id, a screen's name or a host is made of. */
const TEXT = new RegExp(`^[A-Za-z0-9:/_.-]{1,${MOST_TEXT}}$`);
/**
 * The arguments that may be an empty text, because empty means "clear this"
 * (interfaceLookSet: back to "as the account"). Any other argument that is
 * empty is a mistake, and is refused as before.
 */
const MAY_BE_EMPTY: readonly string[] = ["look", "kit", "density", "mode"];
/** The longest JSON text a call may carry, in bytes: as much as the instance takes for a taste or picks. */
export const MOST_JSON = 8192;
/**
 * The arguments that carry a JSON text, a welcome's taste and picks: written
 * as a JSON string literal, of printable ASCII only (one byte each), 1 to
 * MOST_JSON long. Every other argument keeps the plain rule.
 */
const JSON_TEXT: readonly string[] = ["taste", "picks"];
const PRINTABLE = new RegExp(`^[\\x20-\\x7e]{1,${MOST_JSON}}$`);
/** The largest number a call may carry. */
const MOST = 1000;

type Loose = Record<string, unknown>;

const UNREACHABLE: ApiOutcome = { kind: "unreachable" };
const SIGNED_OUT: ApiOutcome = { kind: "signedOut" };

function isObject(value: unknown): value is Loose {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

/** One argument as the call's text writes it. The error names the argument, never its value. */
function argument(key: string, value: unknown): string {
  if (!NAME.test(key)) throw new Error("an argument's name the API port would have to escape");
  if (JSON_TEXT.includes(key)) {
    if (typeof value === "string" && PRINTABLE.test(value)) return `${key}: ${JSON.stringify(value)}`;
    throw new Error(`the argument ${key} holds a text the API port does not send`);
  }
  if (typeof value === "string" && (TEXT.test(value) || (value === "" && MAY_BE_EMPTY.includes(key)))) return `${key}: "${value}"`;
  if (typeof value === "number" && Number.isInteger(value) && value >= 0 && value <= MOST) return `${key}: ${value}`;
  if (typeof value === "boolean") return `${key}: ${value}`;
  throw new Error(`the argument ${key} holds a value the API port would have to escape`);
}

// Restricted arguments must belong to the selected operation. In particular,
// a text that happens to fit TEXT must not pass under an unrelated operation.
const formKeys = new Set(apps.flatMap(a => a.forms.flatMap(f => f.fields.map(field => field.argument))).filter(k => k.endsWith("Key")));

function validatedFields(kind: string, name: string, args: Record<string, string | number>) {
  const model = kind === "builtin" && apps.find(a => a.change === name);
  const form = model && model.forms.find(f => f.operations.includes(String(args.operation)));
  if (form && form.fields.some(f => formKeys.has(f.argument))) {
    const section = model.sections.find(s => s.id === args.section);
    if (!section || !form.sections.includes(section.id) || !!section.detail !== !!args.selection ||
        ["entry", "field", "edits"].some(k => Object.hasOwn(args, k)) || !actionValues(form, args, true))
      throw new Error("invalid action fields");
    return form.fields;
  }
  return [];
}

/**
 * The text of a call: `builtin <name>(<key>: <value>, …)` with the arguments
 * in the order given, `builtin <name>` with none, or `query <name>`. It throws
 * on a name or a value it would have to escape.
 */
export function render(kind: "builtin" | "query", name: string, args?: Record<string, string | number | boolean>): string {
  if (!NAME.test(name)) throw new Error("an operation's name the API port would have to escape");
  // Action forms carry only text and numbers. True or false is an ordinary operand.
  const fields = validatedFields(kind, name, (args ?? {}) as Record<string, string | number>);
  const parts = Object.entries(args ?? {}).map(([key, value]) => {
    if (kind === "builtin" && name === "interfaceChanges" && key === "page" && validCursor(value)) return 'page: "' + value + '"';
    if (key === "passDigestKey" && (kind !== "builtin" || name !== "deployableChange" || args?.section !== "siteAccess" ||
        !args.selection || !["issueAccess","rotateAccess"].includes(String(args.operation)) || !/^[a-f0-9]{64}$/.test(String(value))))
      throw new Error("invalid pass verifier");
    if (formKeys.has(key)) {
      if (!fields.some(f => f.argument === key)) throw new Error("unexpected action field");
      return `${key}: ${JSON.stringify(value)}`;
    }
    if (key === "repoUrl") {
      if (kind !== "builtin" || name !== "deployableSource" || !repositoryURL(value)) throw new Error("invalid repository URL");
      return `repoUrl: "${value}"`;
    }
    const section = kind === "builtin" && name === "deployableSection";
    if (key === "searchKey") {
      if (!section || !searchText(value) || !value.trim()) throw new Error("invalid list search");
      return `searchKey: ${JSON.stringify(value)}`;
    }
    if (section && key === "after" && args?.searchKey && searchCursor(value)) return `after: "${value}"`;
    if (kind === "builtin" && name === "interfaceLookPreview" && key === "instruction") {
      if (typeof value !== "string" || !/^[A-Za-z0-9_-]{1,683}$/.test(value)) throw new Error("invalid appearance instruction");
      return `instruction: "${value}"`;
    }
    // Only the two reviewed editors can carry human text. The operation,
    // operand names and all other parameters retain the ordinary constraints.
    const audience = name === "campaignSaveAudience";
    if (kind === "builtin" && ((audience && key === "description") ||
        ((audience || name === "fleetRename") && key === "name"))) {
      const note = key === "description";
      if (typeof value !== "string" || (!note && (!value.trim() || /\p{Cc}/u.test(value))) ||
          [...value].length > (note ? 1000 : 200) ||
          (!audience && new TextEncoder().encode(value).length > 120)) throw new Error("invalid form text");
      return key + ": " + JSON.stringify(value);
    }
    return argument(key, value);
  });
  return `${kind} ${name}(${parts.join(", ")})`;
}

/**
 * The rows of a successful answer. A builtin's row comes as an object of one
 * key whose value holds the row in payload; a query's row is the element
 * itself. No data is no rows. null when the answer holds no list of rows.
 */
function rowsOf(result: unknown): Loose[] | null {
  if (!isObject(result)) return null;
  if (!("data" in result)) return [];
  const data = result["data"];
  if (!Array.isArray(data)) return null;
  const rows: Loose[] = [];
  for (const element of data) {
    if (!isObject(element)) return null;
    const keys = Object.keys(element);
    const only = keys.length === 1 ? element[keys[0]!] : undefined;
    rows.push(isObject(only) && isObject(only["payload"]) ? only["payload"] : element);
  }
  return rows;
}

/**
 * The protocol code of a refused error's metadata, when it is a text of
 * PROTOCOL_CODES; otherwise none. The engine sends one code from its own
 * fixed list there; nothing else of the answer's text is kept.
 */
function protocolOf(metadata: Loose): ProtocolCode | undefined {
  const code = metadata["code"];
  return typeof code === "string" && (PROTOCOL_CODES as readonly string[]).includes(code) ? (code as ProtocolCode) : undefined;
}

/** The outcome of an answer of status 200. */
function answered(body: unknown): ApiOutcome {
  if (!isObject(body)) return { kind: "failed", reference: "" };
  const errors = body["errors"];
  if (Array.isArray(errors) && errors.length > 0) {
    const first: Loose = isObject(errors[0]) ? errors[0] : {};
    const metadata: Loose = isObject(first["metadata"]) ? first["metadata"] : {};
    const refusal: ApiOutcome = { kind: "refused", code: text(first["code"]), reference: text(metadata["errorId"]) };
    const protocol = protocolOf(metadata);
    return protocol ? { ...refusal, protocol } : refusal;
  }
  const result = body["result"];
  const rows = rowsOf(result);
  const meta = isObject(result) && isObject(result.meta) ? result.meta : undefined;
  if (meta && (meta.hasMore || meta.cursor !== undefined)) {
    const cursor = meta.cursor;
    if (!rows || !validCursor(cursor)) return { kind: "failed", reference: "" };
    return { kind: "rows", rows, cursor };
  }
  return rows ? { kind: "rows", rows } : { kind: "failed", reference: "" };
}

/**
 * The API at base. token gives the access token of the moment; renew asks
 * the sign-in node to continue the session and gives its answer, after which
 * token gives the new one. A call that meets a 401 renews once and is sent
 * once more. Only a renewal the node refuses with status 401 ends the
 * session; one it could not be asked for is unreachable, and any other
 * answer failed.
 */
export function httpApi(
  base: string,
  token: () => string | undefined,
  renew: () => Promise<Result<unknown>>,
  options?: { fetch?: typeof fetch; timeoutMs?: number },
): ApiPort {
  const send = options?.fetch ?? ((input: RequestInfo | URL, init?: RequestInit) => fetch(input, init));
  const timeoutMs = options?.timeoutMs ?? API_TIMEOUT_MS;

  /** Sends the call once: its outcome, or "renew" on a 401. */
  async function once(
    query: string,
    signal?: AbortSignal,
    limit = timeoutMs,
    cursor?: string,
  ): Promise<ApiOutcome | "renew"> {
    const headers: Record<string, string> = { "Content-Type": "application/json" };
    const bearer = token();
    if (bearer) headers["Authorization"] = `Bearer ${bearer}`;
    const controller = new AbortController();
    if (signal?.aborted) return UNREACHABLE;
    const abort = () => controller.abort();
    signal?.addEventListener("abort", abort);
    const timer = setTimeout(abort, limit);
    try {
      let response: Response;
      try {
        response = await send(base + "/memql/query", {
          method: "POST",
          credentials: "omit",
          headers,
          body: JSON.stringify({ query, variables: {}, cursor }),
          signal: controller.signal,
        });
      } catch {
        return UNREACHABLE;
      }
      if (response.status === 401) return "renew";
      let body: unknown;
      try {
        body = await response.json();
      } catch {
        return controller.signal.aborted ? UNREACHABLE : { kind: "failed", reference: "" };
      }
      if (response.status !== 200) return { kind: "failed", reference: isObject(body) ? text(body["error_id"]) : "" };
      return answered(body);
    } finally {
      clearTimeout(timer);
      signal?.removeEventListener("abort", abort);
    }
  }

  async function run(query: string, onceOnly = false, signal?: AbortSignal, cursor?: string): Promise<ApiOutcome> {
    if (cursor !== undefined && !validCursor(cursor)) throw new Error("Invalid continuation");
    const first = await once(query, signal, timeoutMs, cursor);
    if (signal?.aborted) return UNREACHABLE;
    if (first !== "renew") return first;
    // A 401 is an explicit loss of authorization. A scoped read must
    // retire the displayed projection even when renewal is offline.
    const unavailable: ApiOutcome = signal ? { kind: "refused", code: "Unauthenticated", reference: "" } : UNREACHABLE;
    let renewed: Result<unknown>;
    try {
      renewed = await renew();
    } catch {
      return signal?.aborted ? UNREACHABLE : unavailable;
    }
    if (signal?.aborted) return UNREACHABLE;
    if (!renewed.ok) {
      const f = renewed.failure;
      if (f.kind === "unreachable") return unavailable;
      return f.status === 401 ? SIGNED_OUT : { kind: "failed", reference: f.reference };
    }
    // Reauthorize reviewed changes in the form after a refresh. Never
    // submit the reviewed operands under a different session automatically.
    if (onceOnly) return { kind: "refused", code: "SessionChanged", reference: "" };
    const second = await once(query, signal, timeoutMs, cursor);
    if (signal?.aborted) return UNREACHABLE;
    return second === "renew" ? SIGNED_OUT : second;
  }

  return {
    changeSelf:async(op,values,signal)=>{
      const path="/directory.js";
      const module:typeof import("../flow/directory")=await import(path);
      return run(module.personalQuery(op,values),true,signal);
    },
    // Long waits never initiate session renewal. A failed wait causes
    // the observing screen to reauthorize via its ordinary reads.
    changes: async (operation, scope, after, signal, page) => {
      const response = await once(
        render("builtin", "interfaceChanges", {
          scope,
          operation,
          ...(after ? { after } : {}),
          ...(page ? { page } : {}),
        }),
        signal,
        after ? 16000 : 3500,
      );
      return response === "renew" ? UNREACHABLE : response;
    },
    call: async (name, args, signal) =>
      run(render("builtin", name, args), ["campaignSaveAudience","fleetRename","accountSwitch","brandKitSelectDefault","brandKitDelete","fleetPause","fleetPrivate","fleetRevoke","fleetManageRevoke","campaignSetJourneyState","fleetPairCode"].includes(name), signal),
    query: async (name, args, signal, cursor) => run(render("query", name, args), false, signal, cursor),
  };
}
