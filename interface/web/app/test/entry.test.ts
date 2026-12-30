// The page's entry: the code leaves the address before anything is read, and
// the page starts when its settings cannot be read. Fake ports, the plain way
// to draw, an address made by the test.
import { test, ok, same } from "./harness";
import { SESSION, fakePorts, later, refused, settled } from "./fakes";
import { ownerView, primaries, stage, unstage } from "./fixtures";
import type { Result, Session } from "../src/ports";
import { plain } from "../src/draw/plain/plain";
import builtinViews from "../src/builtin/views.json";
import { parseView } from "../src/view";
import { sayAsHere, viewFor, type ShellPorts } from "../src/shell";
import { identityOf, startPage, type PageAddress, type Settings } from "../src/entry";

/** An address at the path and hash, whose replace is listed in the log, as history would change it. */
function addressAt(pathname: string, hash: string, log: string[]): PageAddress {
  const address: PageAddress = {
    pathname,
    hash,
    replace(path) {
      log.push(`replace ${path}`);
      address.pathname = path;
      address.hash = "";
    },
  };
  return address;
}

/**
 * Fake ports whose views cannot be read, with each registerBegin's
 * authorization. Refresh answers as the answers say, in turn, then with no
 * session.
 */
function entryPorts(log: string[], refreshes: Result<Session>[] = []) {
  const ports = fakePorts();
  ports.identity.refresh = () => Promise.resolve(refreshes.shift() ?? refused<Session>(401, "invalid_grant"));
  const authorizations: string[] = [];
  const { registerBegin } = ports.identity;
  ports.identity.registerBegin = (authorization, label) => (authorizations.push(authorization), registerBegin(authorization, label));
  const given: Settings[] = [];
  const portsFor = (settings: Settings): ShellPorts => {
    log.push("ports");
    given.push(settings);
    return {
      ...ports,
      views: { read: () => (log.push("views.read"), Promise.resolve({ ok: false, failure: { kind: "unreachable" } })) },
      way: plain,
    };
  };
  return { authorizations, given, portsFor };
}

async function until(what: string, holds: () => boolean, rounds = 200): Promise<void> {
  for (let i = 0; i < rounds; i++) {
    if (holds()) return;
    await settled();
  }
  throw new Error(`never: ${what}`);
}

/** Counts the errors the page reports, keeping them out of the console, until stopped. */
function reported(): { count(): number; stop(): void } {
  let n = 0;
  const seen = (e: ErrorEvent) => {
    n++;
    e.preventDefault();
  };
  window.addEventListener("error", seen);
  return { count: () => n, stop: () => window.removeEventListener("error", seen) };
}

const never = () => new Promise<unknown>(() => {});

test("entry: the code leaves the address before the settings are read", async () => {
  const log: string[] = [];
  const address = addressAt("/identity/enroll", "#code=a%2Bb", log);
  const settings = later<unknown>();
  const { authorizations, given, portsFor } = entryPorts(log);
  const host = stage(1280);
  log.push("start");
  const starting = startPage(host, address, () => (log.push("settings"), settings.call()), portsFor, { signedIn: () => {} });
  let page: { stop(): void } | undefined;
  try {
    same(address.hash, "", "the hash at once, before the settings answer");
    same(log.slice(0, 2), ["start", "replace /identity/enroll"], "the first things done");
    settings.answer({ identity: "http://node.test", api: "" });
    page = await starting;
    same(given, [{ identity: "http://node.test", api: "" }], "the settings the ports were made with");
    await until("add-passkey's start is drawn", () => host.dataset.step === "start");
    primaries(host)[0]!.click();
    await until("the passkey is added", () => host.dataset.step === "done");
    same(authorizations, ["Enrolment a+b"], "registerBegin's authorization");
  } finally {
    page?.stop();
    unstage();
  }
});

test("entry: a code on another path is left in the address", async () => {
  const log: string[] = [];
  const address = addressAt("/", "#code=abc", log);
  const { portsFor } = entryPorts(log);
  const host = stage(1280);
  const page = await startPage(host, address, () => Promise.resolve({ identity: "", api: "" }), portsFor, { signedIn: () => {} });
  try {
    await until("sign-in is drawn", () => host.dataset.step === "start");
    same(address.hash, "#code=abc", "the hash");
    ok(!log.some((l) => l.startsWith("replace")), `the address was replaced: ${log}`);
  } finally {
    page.stop();
    unstage();
  }
});

test("entry: settings that never answer still give a drawn screen", async () => {
  const errors = reported();
  const log: string[] = [];
  const { given, portsFor } = entryPorts(log);
  const host = stage(1280);
  let page: { stop(): void } | undefined;
  try {
    page = await startPage(host, addressAt("/", "", log), never, portsFor, { signedIn: () => {} }, 50);
    same(given, [{ identity: "", api: "" }], "the fallback settings");
    await until("sign-in is drawn", () => host.dataset.step === "start");
    same(errors.count(), 1, "errors reported");
  } finally {
    errors.stop();
    page?.stop();
    unstage();
  }
});

test("entry: settings that are not the settings fall back", async () => {
  for (const answer of [[], { identity: 3, api: "" }, { identity: "x" }, null]) {
    const errors = reported();
    const log: string[] = [];
    const { given, portsFor } = entryPorts(log);
    const host = stage(1280);
    let page: { stop(): void } | undefined;
    try {
      page = await startPage(host, addressAt("/", "", log), () => Promise.resolve(answer), portsFor, { signedIn: () => {} });
      same(given, [{ identity: "", api: "" }], `the settings for ${JSON.stringify(answer)}`);
      same(errors.count(), 1, `errors reported for ${JSON.stringify(answer)}`);
    } finally {
      errors.stop();
      page?.stop();
      unstage();
    }
  }
});

test("the sandbox link is taken out of the address before anything else", async () => {
  const log: string[] = [];
  const link = "#site=" + "a".repeat(64) + "&host=test--demo.example.test&challenge=" + "b".repeat(64);
  const address = addressAt("/sandbox", link, log);
  const settings = later<unknown>();
  const { portsFor } = entryPorts(log, [refused<Session>(401, "invalid_grant"), { ok: true, value: SESSION }]);
  const host = stage(1280);
  const handed: string[] = [];
  log.push("start");
  const starting = startPage(host, address, () => (log.push("settings"), settings.call()), portsFor, {
    signedIn: (_session, _signOut, place) => {
      handed.push(place.pathname, place.hash, place.hash);
    },
  });
  let page: { stop(): void } | undefined;
  try {
    same(address.hash, "", "the hash at once, before the settings answer");
    same(log.slice(0, 2), ["start", "replace /sandbox"], "the first things done");
    settings.answer({ identity: "", api: "" });
    page = await starting;
    await until("sign-in is drawn", () => host.dataset.step === "start");
    primaries(host)[0]!.click();
    await until("signedIn is called", () => handed.length > 0);
    same(handed, ["/sandbox", link, ""], "the place handed over: its path, the link once, then nothing");
    same(address.hash, "", "the hash at the end");
  } finally {
    page?.stop();
    unstage();
  }
});

test("entry: a settings read that throws at once still gives a drawn screen", async () => {
  const errors = reported();
  const log: string[] = [];
  const { given, portsFor } = entryPorts(log);
  const host = stage(1280);
  let page: { stop(): void } | undefined;
  try {
    const throwing = (): Promise<unknown> => {
      throw new Error("no fetch here");
    };
    page = await startPage(host, addressAt("/", "", log), throwing, portsFor, { signedIn: () => {} });
    same(given, [{ identity: "", api: "" }], "the fallback settings");
    await until("sign-in is drawn", () => host.dataset.step === "start");
    same(errors.count(), 1, "errors reported");
  } finally {
    errors.stop();
    page?.stop();
    unstage();
  }
});

test("email sign-in removes the fragment before settings, awaits a click and resumes the session", async () => {
  const log: string[]=[];
  const token="x".repeat(43);
  const address=addressAt("/deployables","#signin="+token,log);
  const {portsFor}=entryPorts(log,[refused(401,"invalid_grant"),{ok:true,value:SESSION}]);
  const host=stage(1280);
  let signed=false, spent=0;
  const page=await startPage(host,address,async()=>{
    same(address.hash,"","no fragment at settings");
    return {identity:"",api:""};
  },(cfg)=>{
    const p=portsFor(cfg);
    p.identity.email=async(op,input)=>{
      if(op==="complete"){same(input,token,"completion");spent++}
      return {ok:true,value:true};
    };
    return p;
  },{signedIn(_s,_out,place){same(place.pathname,"/deployables","return to the app");signed=true}});
  try{
    await until("confirmation",()=>!!host.textContent?.includes("Finish signing in"));
    same(spent,0,"never redeem from a page load");
    ok(!host.innerHTML.includes(token),"secret displayed");
    primaries(host)[0]!.click();
    await until("session",()=>signed);
    same(spent,1,"once");
  }finally{page.stop();unstage()}
});

test("a signed-out app can request a link from the generated form and preserve its route", async () => {
  const log: string[] = [];
  const { portsFor } = entryPorts(log);
  const host = stage(1280);
  let sent = false;
  const page = await startPage(host, addressAt("/deployables", "", log), async () => ({ identity: "", api: "" }), cfg => {
    const p = portsFor(cfg);
    p.identity.email = async (op, input, path) => {
      if (op === "request") {
        same(input, "operator@example.org", "mailbox");
        same(path, "/deployables", "registered app path");
        sent = true;
      }
      return { ok: true, value: true };
    };
    return p;
  }, { signedIn() { throw new Error("no redemption"); } });
  try {
    await until("method selection", () => host.dataset.step === "methods");
    const buttons = Array.from(host.querySelectorAll("button"));
    ok(buttons.some(b => b.textContent?.includes("Continue with a passkey")), "existing factor");
    buttons.find(b => b.textContent?.includes("Email me a sign-in link"))!.click();
    await until("address field", () => host.dataset.step === "email");
    const box = host.querySelector<HTMLInputElement>('input[type="email"]')!;
    box.value = "operator@example.org";
    box.dispatchEvent(new Event("input", { bubbles:true }));
    primaries(host)[0]!.click();
    await until("neutral result", () => host.dataset.step === "sent");
    ok(sent && !host.textContent?.includes("operator@example.org"), "neutral answer");
  } finally {
    page.stop();
    unstage();
  }
});

test("entry: an owner's link leaves the address before the settings are read, and its setup reaches the ports", async () => {
  const log: string[] = [];
  const address = addressAt("/identity/setup", "#handoff=proof", log);
  const { given, portsFor } = entryPorts(log);
  const host = stage(1280);
  const asked: unknown[] = [];
  const page = await startPage(host, address, async () => {
    same([address.pathname, address.hash], ["/identity/setup", ""], "the address at the settings");
    return { firstOwner: true, identity: "http://node.test", api: "" };
  }, (settings) => {
    const p = portsFor(settings);
    p.identity.firstOwner = async () => "claimed";
    p.identity.ownership = async (body) => (asked.push(body), refused(403, "forbidden"));
    p.views = { read: async () => ({ ok: true, value: ownerView("acceptOwner") }) };
    return p;
  }, { signedIn: () => {} });
  try {
    same(given, [{ firstOwner: true, identity: "http://node.test", api: "" }], "the settings the ports were made with");
    await until("the invitation is reviewed", () => asked.length > 0);
    same(asked, [{ action: "review", proof: "proof" }], "the link's token");
  } finally {
    page.stop();
    unstage();
  }
});

test("entry: where no owner is invited an owner's page says so and asks for nothing", async () => {
  const log: string[] = [];
  const { given, portsFor } = entryPorts(log);
  const host = stage(1280);
  const page = await startPage(host, addressAt("/identity/setup", "#handoff=proof", log), async () => ({ identity: "", api: "" }), portsFor, { signedIn: () => {} });
  try {
    ok(host.textContent!.startsWith("Setup unavailable"), `the page: ${host.textContent}`);
    same(given, [], "ports made");
  } finally {
    page.stop();
    unstage();
  }
});

test("entry: the sign-in node takes calls about the owners only where the settings say so", () => {
  const settings = { identity: "https://identity.example.test", api: "" };
  const invites = identityOf({ ...settings, firstOwner: true });
  ok(invites.ownership && invites.firstOwner, "no calls about the owners");
  const plain = identityOf(settings);
  ok(!plain.ownership && !plain.firstOwner, "calls about the owners with the setting off");
});

test("entry: a built-in screen says what the settings say it says here", async () => {
  const start = (more: Partial<Settings> = {}) =>
    startPage(stage(1280), addressAt("/signed-out", "", []), () => Promise.resolve({ identity: "", api: "", ...more }), entryPorts([]).portsFor, { signedIn() {} });
  const notice = () => viewFor(plain, "identity/sign-in", []).contents.steps.flatMap((s) => s.notices ?? []).find((n) => n.id === "account-not-active")!.text;
  const word = () => viewFor(plain, "os/home", []).contents.words!["role-both"];
  // The view as the API answers it has the deployables too: only the page knows what is at its address.
  const leads = (read?: unknown) => viewFor(plain, "os/home", ["home"], read).contents.steps.find((s) => s.id === "home")!.actions!.map((a) => a.does);
  const read = parseView(builtinViews["os/home"]).view;
  const [ran, called] = [notice(), word()];
  try {
    const page = await start({ people: true, says: { "identity/sign-in": { "account-not-active": "Ask the Owner." }, "os/home": { "role-both": "Owner" } } });
    same([notice(), word()], ["Ask the Owner.", "Owner"], "with words of its own");
    for (const view of [leads(), leads(read)]) same(view, ["openPeople", "openScreens", "openLook", "openOwnership", "signOut"], "beside MemQL OS");
    page.stop();
    (await start()).stop();
    same([notice(), word()], [ran, called], "with none");
    for (const view of [leads(), leads(read)]) same(view, ["openApp", "openScreens", "openLook", "openOwnership", "signOut"], "alone");
  } finally {
    sayAsHere();
    unstage();
  }
});
