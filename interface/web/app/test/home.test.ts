// Home: the person's name, account and role, read from the instance's own data
// through a fake API port; what it shows when the API cannot answer.
import { test, same } from "./harness";
import { fakeApi, fakePorts, later, refused, rows, settled, watched, type ApiAnswer } from "./fakes";
import type { ApiOutcome, Result } from "../src/ports";
import type { Ownership } from "../src/flow/ownership";
import { PAUSE_MS } from "../src/flow/gate";
import { factsOf, homeFlow } from "../src/flow/home";
import builtinViews from "../src/builtin/views.json";

const WORDS = {
  "role-owner": "Owner",
  "role-viewer": "Viewer",
  "role-both": "Instance Owner and Organization Owner",
  "role-instance-owner": "Instance Owner",
  "role-organization-owner": "Organization Owner",
};

const USER = rows({ displayName: "Instance Owner", role: "owner", primaryEmail: "owner@example.test" });

/** myAccounts' row for the accounts and the session's account, if any. */
function accounts(list: Record<string, unknown>[], sessionAccountId?: string) {
  return rows({ accounts: list, ...(sessionAccountId === undefined ? {} : { sessionAccountId }) });
}

/** Home on a fake API, with its ends listed; owners is what Identity answers about the owner roles. */
function homeWith(answers: Record<string, ApiAnswer>, owners?: Result<Ownership>, oneOwner = false) {
  const api = fakeApi(answers);
  const clock = fakePorts().clock;
  const ended: string[] = [];
  const about = owners ? { readOwnership: async () => owners, ownership: (v: Ownership) => void ended.push("ownership " + JSON.stringify(v)) } : {};
  const flow = homeFlow(api, { ...about, openScreens: () => ended.push("openScreens"), openLook: () => ended.push("openLook"), openPeople: () => ended.push("openPeople"), signOut: () => ended.push("signOut") }, { clock, words: WORDS, oneOwner });
  return { api, clock, ended, flow, seen: watched(flow) };
}

test("home shows the person's name, account and role", async () => {
  const two = [
    { accountId: "self", name: "Example Organization", primary: true, role: "owner" },
    { accountId: "other", name: "Second Account", primary: false, role: "viewer" },
  ];
  const home = homeWith({ currentUser: USER, myAccounts: accounts(two, "other") });
  same(home.flow.state().step, "loading", "the first step");
  await settled();
  same(home.api.calls, ["query currentUser()", "builtin myAccounts()"], "the calls");
  same(home.flow.state().step, "home", "the step");
  same(home.flow.state().facts, { name: "Instance Owner", account: "Second Account", role: "Viewer" }, "the session's account");

  const primary = homeWith({
    currentUser: USER,
    myAccounts: accounts([
      { accountId: "other", name: "Second Account", primary: false, role: "owner" },
      { accountId: "self", name: "Example Organization", primary: true, role: "auditor" },
    ]),
  });
  await settled();
  same(primary.flow.state().facts, { name: "Instance Owner", account: "Example Organization", role: "auditor" }, "the primary account, a role with no word");

  await home.flow.act("openScreens");
  await home.flow.act("openPeople");
  await home.flow.act("signOut");
  same(home.ended, ["openScreens", "openPeople", "signOut"], "the ends");
});

test("home says what somebody is in a word, whatever they are", () => {
  const words = builtinViews["os/home"].contents.words;
  for (const [role, word] of [["owner", "Owner"], ["manager", "Manager"], ["member", "Member"], ["developer", "Developer"], ["admin", "Admin"], ["user", "Member"], ["viewer", "Viewer"],
    ["instance-owner", "Instance Owner"], ["organization-owner", "Organization Owner"]]) {
    same(factsOf([], [{ accounts: [{ accountId: "self", primary: true, role }] }], words), { role: word }, `the word for ${role}`);
  }
});

test("home says the instance can't be reached, and loads again on Try again", async () => {
  const answers: ApiAnswer[] = [{ kind: "unreachable" }, USER];
  const home = homeWith({ currentUser: () => answers.shift() as never, myAccounts: accounts([{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }]) });
  await settled();
  same(home.flow.state().step, "problem", "the step");
  same(home.flow.state().notice, { id: "unreachable" }, "the notice");
  home.clock.advance(PAUSE_MS);
  await home.flow.act("load");
  same(home.seen.steps, ["problem", "loading", "home"], "the steps");
  same(home.flow.state().facts?.name, "Instance Owner", "the name");
  same(home.api.calls.length, 4, "calls");
});

test("home shows a refusal's reference", async () => {
  const cases: [ApiAnswer, unknown][] = [
    [{ kind: "refused", code: "Internal", reference: "ERR-1" }, { id: "server", reference: "ERR-1" }],
    [{ kind: "failed", reference: "ERR-2" }, { id: "server", reference: "ERR-2" }],
    [{ kind: "failed", reference: "" }, { id: "server" }],
  ];
  for (const [answer, notice] of cases) {
    const home = homeWith({ currentUser: USER, myAccounts: answer });
    await settled();
    same(home.flow.state().step, "problem", `the step for ${JSON.stringify(answer)}`);
    same(home.flow.state().notice, notice, `the notice for ${JSON.stringify(answer)}`);
    same(home.ended, [], "the ends");
  }
});

test("home signs out when the session has ended", async () => {
  const home = homeWith({ currentUser: { kind: "signedOut" }, myAccounts: { kind: "signedOut" } });
  await settled();
  same(home.ended, ["signOut"], "the ends");
  same(home.flow.state().step, "loading", "the step");
});

const ONE = accounts([{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }]);

test("home loads again after a reset while its first load is still running", async () => {
  const first = later<ApiOutcome>();
  const answers: (() => Promise<ApiOutcome> | ApiOutcome)[] = [() => first.call(), () => USER];
  const home = homeWith({ currentUser: () => answers.shift()!(), myAccounts: ONE });
  await settled();
  same(home.flow.state().step, "loading", "while the first load runs");
  home.flow.reset();
  await settled();
  same(home.flow.state().step, "home", "the step after the reset");
  same(home.api.calls.filter((c) => c === "query currentUser()").length, 2, "loads");
  first.answer({ kind: "unreachable" });
  await settled();
  same([home.flow.state().step, home.flow.state().notice], ["home", undefined], "after the stopped load answers");
  same(home.flow.state().facts?.name, "Instance Owner", "the name");
});

test("home loads again after a reset within the gate's pause", async () => {
  const answers: ApiOutcome[] = [{ kind: "unreachable" }, USER];
  const home = homeWith({ currentUser: () => answers.shift()!, myAccounts: ONE });
  await settled();
  same(home.flow.state().step, "problem", "the first load's step");
  home.flow.reset();
  await settled();
  same(home.flow.state().step, "home", "the step after the reset");
  same(home.api.calls.filter((c) => c === "query currentUser()").length, 2, "loads");
});

test("home's Your look opens Your look", async () => {
  const home = homeWith({ currentUser: USER, myAccounts: ONE });
  await settled();
  await home.flow.act("openLook");
  same(home.ended, ["openLook"], "the ends");
});

/** myAccounts' row of an owner, with what it says of recovery keys. */
function withRecovery(recoveryKey: unknown) {
  return rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }], recoveryKey });
}

test("home says to its person and to the owners that a recovery key was used, and from when it works", async () => {
  const opensAt = "2026-05-06T07:08:09.123456789Z";
  const from = new Date(opensAt).toLocaleString();
  const cases: [Record<string, unknown>, string][] = [
    [{ opensAt, own: true, owns: "instance" }, "recovery-own"],
    [{ opensAt, own: true, owns: "" }, "recovery-own"],
    [{ opensAt, own: false, owns: "instance" }, "recovery-owner"],
    [{ opensAt, own: false, owns: "organization" }, "recovery-owner"],
    [{ opensAt, own: false, owns: "" }, "recovery-other"],
  ];
  for (const [said, id] of cases) {
    const home = homeWith({ currentUser: USER, myAccounts: withRecovery(said) });
    await settled();
    same([home.flow.state().step, home.flow.state().notice], ["home", { id }], `the notice for ${JSON.stringify(said)}`);
    same(home.flow.state().facts, { name: "Instance Owner", account: "Example Organization", role: "Owner", recovery: from }, `the facts for ${JSON.stringify(said)}`);
  }
  const unreadable = homeWith({ currentUser: USER, myAccounts: withRecovery({ opensAt: "soon", own: true, owns: "instance" }) });
  await settled();
  same([unreadable.flow.state().notice, unreadable.flow.state().facts?.recovery], [{ id: "recovery-own" }, undefined], "a time that cannot be read hides nothing else");
});

test("while the letter about a used recovery key has not gone out, home says when its day begins and what to do", async () => {
  for (const opensAt of [undefined, ""]) {
    const home = homeWith({ currentUser: USER, myAccounts: withRecovery({ opensAt, letterOwed: true, own: true, owns: "instance" }) });
    await settled();
    same([home.flow.state().step, home.flow.state().notice], ["home", { id: "recovery-own" }], "the notice");
    same(home.flow.state().facts?.recovery, "A day after its letter goes out. It hasn’t yet: if none comes, tell whoever runs the instance.", "from when it works");
  }
});

test("home says to the Instance Owner that they have no recovery key, and nothing where there is nothing to say", async () => {
  const cases: [unknown, unknown][] = [[{ missing: true }, { id: "recovery-missing" }], [undefined, undefined], [null, undefined], [{}, undefined], ["missing", undefined]];
  for (const [said, notice] of cases) {
    const home = homeWith({ currentUser: USER, myAccounts: withRecovery(said) });
    await settled();
    same([home.flow.state().step, home.flow.state().notice, home.flow.state().facts?.recovery], ["home", notice, undefined], `for ${JSON.stringify(said)}`);
  }
});

test("while a recovery key waits, home opens Ownership only when it is asked to", async () => {
  const due: Result<Ownership> = { ok: true, value: { instance: true, organization: true, reminder: true } };
  const opensAt = "2026-05-06T07:08:09Z";
  for (const [said, opened] of [[{ opensAt, own: true, owns: "instance" }, 0], [{ missing: true }, 1]] as const) {
    const home = homeWith({ currentUser: USER, myAccounts: withRecovery(said) }, due);
    await settled();
    same(home.flow.state().step, "home", "the step");
    same(home.ended.length, opened, `opened by itself for ${JSON.stringify(said)}`);
    await home.flow.act("openOwnership");
    same(home.ended.length, opened + 1, "opened by its action");
  }
});

test("home calls the one Owner that, and reminds them of nothing", async () => {
  for (const value of [{ instance: true, organization: true }, { instance: true }, { instance: true, organization: true, reminder: true }, { instance: true, choose: true }]) {
    const home = homeWith({ currentUser: USER, myAccounts: ONE }, { ok: true, value }, true);
    await settled();
    same([home.flow.state().facts?.role, home.ended], ["Owner", []], JSON.stringify(value));
    await home.flow.act("openOwnership");
    same(home.ended, ["ownership " + JSON.stringify(value)], "opened by its action");
  }
});

test("home names the owner role, offers Ownership to an owner only, and opens it when a choice or a reminder is due", async () => {
  const answers = { currentUser: USER, myAccounts: accounts([{ accountId: "self", name: "Example Organization", primary: true, role: "viewer" }]) };
  const cases: [Result<Ownership>, string, boolean, boolean][] = [
    [{ ok: true, value: { instance: true, organization: true } }, "Instance Owner and Organization Owner", true, false],
    [{ ok: true, value: { instance: true, organization: true, reminder: true } }, "Instance Owner and Organization Owner", true, true],
    [{ ok: true, value: { instance: true } }, "Instance Owner", true, false],
    [{ ok: true, value: { organization: true } }, "Organization Owner", true, false],
    [{ ok: true, value: { instance: true, choose: true } }, "Instance Owner", true, true],
    [{ ok: true, value: { instance: true, choose: true, deferred: true } }, "Instance Owner", true, false],
    [{ ok: true, value: { instance: true, choose: true, pending: "organization" } }, "Instance Owner", true, false],
    [refused(403, "forbidden"), "Viewer", false, false],
  ];
  for (const [owners, role, offered, opens] of cases) {
    const what = JSON.stringify(owners);
    const home = homeWith(answers, owners);
    await settled();
    same(home.flow.state().step, "home", `the step for ${what}`);
    same(home.flow.state().facts?.role, role, `the role for ${what}`);
    same(!home.flow.state().off?.includes("ownership"), offered, `Ownership offered for ${what}`);
    const opened = owners.ok ? ["ownership " + JSON.stringify(owners.value)] : [];
    same(home.ended, opens ? opened : [], `opened by itself for ${what}`);
    home.ended.length = 0;
    await home.flow.act("openOwnership");
    same(home.ended, opened, `opened by its action for ${what}`);
  }
});
