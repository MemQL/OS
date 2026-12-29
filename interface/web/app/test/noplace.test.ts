// Somebody who has signed in and has no place in the organization reads that
// they are not on the team and whom to ask, on every path, and may sign out.
import { test, ok, same } from "./harness";
import { SESSION, fakeApi, fakePorts, rows, settled, unreachable, type ApiAnswer } from "./fakes";
import { own, role, stage, unstage } from "./fixtures";
import type { Session } from "../src/ports";
import { plain } from "../src/draw/plain/plain";
import { startSignedIn } from "../src/signedin";

const NO_PLACE: ApiAnswer = { kind: "refused", code: "PermissionDenied", reference: "ERR-PLACE", protocol: "no_place" };
/** What the instance still answers them. */
const OUTSIDE: Record<string, ApiAnswer> = {
  currentUser: rows({ displayName: "Example Person", role: "viewer" }),
  myAccounts: rows({ accounts: [], sessionAccountId: "" }),
  interfaceViewRead: NO_PLACE,
  interfaceLookRead: NO_PLACE,
  deployablesInventory: NO_PLACE,
};

async function until(what: string, holds: () => boolean): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (holds()) return;
    await settled();
  }
  throw new Error(`never: ${what}`);
}

function startedAt(pathname: string, answers: Record<string, ApiAnswer> = {}, session: Session = SESSION, script: Parameters<typeof fakePorts>[0] = {}) {
  const host = stage(1280);
  const place = { pathname, hash: "", replace: (to: string) => void (place.pathname = to) };
  const ports = fakePorts(script);
  const api = fakeApi({ ...OUTSIDE, ...answers });
  let signedOut = 0;
  const inner = startSignedIn(host, place, session, () => signedOut++, {
    identity: ports.identity, passkey: ports.passkey, api: () => api, way: plain, clock: ports.clock, ownHost: "os.example.test", leave: () => {},
  });
  return {
    host, api, signedOut: () => signedOut, step: () => host.dataset.step,
    press: (action: string) => own<HTMLButtonElement>(host, `[data-action="${action}"]`)[0]!.click(),
    stop() {
      inner.stop();
      unstage();
    },
  };
}

test("no place: every path says that they are not on the team, and whom to ask", async () => {
  for (const path of ["/", "/screens", "/look", "/deployables"]) {
    const page = startedAt(path);
    try {
      await until(`${path} says so`, () => page.step() === "no-place");
      same(role(page.host, "title")?.textContent, "You aren't on the team here", `the title on ${path}`);
      ok(role(page.host, "lead")?.textContent?.includes("ask its Owner or a Manager"), `whom to ask on ${path}`);
      same(own<HTMLButtonElement>(page.host, "[data-action]").map((b) => b.textContent), ["Sign out"], `the actions on ${path}`);
      ok(!page.host.textContent!.includes("ERR-PLACE"), "an error is shown");
      await settled();
      same(page.step(), "no-place", `${path} stays`);
    } finally {
      page.stop();
    }
  }
});

test("no place: they sign out, and stay when that fails", async () => {
  let page = startedAt("/");
  try {
    await until("it says so", () => page.step() === "no-place");
    page.press("sign-out");
    await until("they are signed out", () => page.signedOut() === 1);
  } finally {
    page.stop();
  }
  page = startedAt("/", {}, SESSION, { logout: unreachable() });
  try {
    await until("it says so", () => page.step() === "no-place");
    page.press("sign-out");
    await until("it says why not", () => page.host.textContent!.includes("Can't reach the instance"));
    same([page.step(), page.signedOut()], ["no-place", 0], "where they are");
  } finally {
    page.stop();
  }
});

test("no place: what they are told of their earlier access comes first", async () => {
  const page = startedAt("/", {}, { ...SESSION, earlierAccessEndedAt: "2026-12-24T05:30:00Z" });
  try {
    await until("they are told", () => page.step() === "access-ended");
    await settled();
    same(page.step(), "access-ended", "it stays until they go on");
    page.press("continue");
    await until("then it says so", () => page.step() === "no-place");
  } finally {
    page.stop();
  }
});

test("no place: a screen that is open gives way when the instance says so", async () => {
  let taken = false;
  const failed: ApiAnswer = { kind: "failed", reference: "" };
  const page = startedAt("/", {
    myAccounts: rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "member" }], sessionAccountId: "self" }),
    interfaceLookRead: failed, deployablesInventory: failed,
    interfaceViewRead: () => (taken ? NO_PLACE : failed),
  });
  try {
    await until("home is drawn", () => page.step() === "home");
    taken = true;
    page.press("screens");
    await until("it says so", () => page.step() === "no-place");
  } finally {
    page.stop();
  }
});
