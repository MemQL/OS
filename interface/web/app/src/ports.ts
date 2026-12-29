// The ports: what a flow asks of the world outside the page. The sign-in node
// answers through IdentityPort, the browser's passkeys through PasskeyPort,
// the instance's API through ApiPort, and time through Clock. Tests give fakes, the preview a stand-in, and the
// page the real ones, and the flows do not know which.

/** The sign-in node said no: its status, its code and a reference to quote. */
export interface Refusal {
  kind: "refused";
  status: number;
  code: string;
  reference: string;
}

/** The sign-in node could not be reached, or did not answer in time. */
export interface Unreachable {
  kind: "unreachable";
}

export type Failure = Refusal | Unreachable;

/** A call's answer: its value, or why there is none. */
export type Result<T> = { ok: true; value: T } | { ok: false; failure: Failure };

/** A session: the access token, kept in memory only, and its life in seconds. */
export interface Session {
  accessToken: string;
  expiresIn: number;
  /**
   * When every passkey and sign-in from before this session ended: only in the
   * session of the sign-in that first showed that the person's email address is
   * theirs, and at each of its refreshes.
   */
  earlierAccessEndedAt?: string;
  /** Whose session it is: the person's id, as the access token names it, for telling another person's session from theirs. */
  person?: string;
}

/** A passkey ceremony begun: its id, and the options to hand the browser. */
export interface Challenge {
  challengeId: string;
  publicKey: unknown;
}

/** The sign-in node's calls. */
export type SetupCall = (op: "status" | "exchange" | "send" | "verify" | "resume", body?: Record<string, string>) => Promise<string>;
export interface IdentityPort {
  /** Whether one person has the instance and the organization, and hands on both at once. */
  oneOwner?: boolean;
  /** There, one of Identity's calls about who has the instance, by its path under /auth/. */
  team?(path: string, body: Record<string, unknown>, token?: string): Promise<Result<Record<string, unknown>>>;
  firstOwner?: SetupCall;
  /** A call about the owner roles: with the person's token, or with the proof an invitation's link holds. */
  ownership?(body: Record<string, unknown>, token?: string): Promise<Result<import("./flow/ownership").Reply>>;
  email?(op: "methods" | "request" | "complete" | "cancel" | "redeem", input?: string, path?: string): Promise<Result<boolean | { transfer: true; pending: boolean }>>;
  generateEmailCode?(token: string): Promise<Result<{code: string; seconds: number}>>;
  loginBegin(): Promise<Result<Challenge>>;
  loginFinish(challengeId: string, credential: unknown): Promise<Result<{ redirectTo: string }>>;
  registerBegin(authorization: string, label: string): Promise<Result<Challenge>>;
  registerFinish(
    authorization: string,
    challengeId: string,
    label: string,
    credential: unknown,
  ): Promise<Result<{ label: string }>>;
  refresh(): Promise<Result<Session>>;
  logout(): Promise<Result<null>>;
}

/** What the browser's passkey prompt ended with. */
export type PasskeyOutcome =
  | { kind: "credential"; credential: unknown }
  | { kind: "cancelled" }
  | { kind: "unsupported" }
  /** create only: this device already holds a passkey for this person. */
  | { kind: "duplicate" }
  /** The browser gave an error the port does not know. */
  | { kind: "failed" };

/** The browser's passkeys. A call whose signal aborts ends as cancelled. */
export interface PasskeyPort {
  supported(): boolean;
  get(publicKey: unknown, signal: AbortSignal): Promise<PasskeyOutcome>;
  create(publicKey: unknown, signal: AbortSignal): Promise<PasskeyOutcome>;
}

/** Time: now in milliseconds, and a run after a while, which after's return cancels. */
export interface Clock {
  now(): number;
  after(ms: number, run: () => void): () => void;
}

/** The protocol codes of a refusal the page reads (errors[0].metadata.code): a closed list. */
export const PROTOCOL_CODES = ["VALIDATION_FAILED", "address_not_shown", "no_place"] as const;

/** A protocol code of PROTOCOL_CODES. */
export type ProtocolCode = (typeof PROTOCOL_CODES)[number];

/** What the instance's API answered a call. */
export type ApiOutcome =
  | { kind: "rows"; rows: Record<string, unknown>[] }
  /**
   * The operation said no: InvalidArgument, PermissionDenied,
   * FailedPrecondition, Unavailable, Internal; with the protocol code the answer
   * gives, when it is one of PROTOCOL_CODES.
   */
  | { kind: "refused"; code: string; reference: string; protocol?: ProtocolCode }
  /** The session has ended. */
  | { kind: "signedOut" }
  /** No answer within 30 seconds, or no connection. */
  | { kind: "unreachable" }
  /** Any other answer. */
  | { kind: "failed"; reference: string };

/** The instance's API, as the signed-in person. */
export interface ApiPort {
  /** Runs `builtin <name>(<args>)`. */
  call(name: string, args?: Record<string, string | number>): Promise<ApiOutcome>;
  /** Runs `query <name>`. */
  query(name: string): Promise<ApiOutcome>;
}

export interface Ports {
  copyText?(text: string): Promise<void>;
  identity: IdentityPort;
  passkey: PasskeyPort;
  clock: Clock;
}
