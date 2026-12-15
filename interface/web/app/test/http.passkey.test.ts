// The browser's passkey port: this browser reads the stand-in's options, and
// every answer a browser can give becomes an outcome, never a throw.
import { test, ok, same } from "./harness";
import { browserPasskey, type PasskeyBrowser } from "../src/http/passkey";
import { httpIdentity } from "../src/http/identity";

type Answer = { toJSON(): unknown } | null;

/** A browser that parses nothing and answers both prompts the same way. */
function browser(answer: () => Promise<Answer>): PasskeyBrowser {
  return { parseRequest: (json) => json, parseCreation: (json) => json, get: answer, create: answer };
}

function rejecting(error: unknown): PasskeyBrowser {
  return browser(() => Promise.reject(error));
}

const signal = new AbortController().signal;

test("this browser parses the stand-in's passkey options", async () => {
  const config = (await (await fetch("/config.json")).json()) as { standin: string; code: string };
  const port = httpIdentity(config.standin);
  const login = await port.loginBegin();
  ok(login.ok, "loginBegin");
  const register = await port.registerBegin("Enrolment " + config.code, "Test");
  ok(register.ok, `registerBegin: ${JSON.stringify(register)}`);
  const parsed = [
    PublicKeyCredential.parseRequestOptionsFromJSON(login.value.publicKey as PublicKeyCredentialRequestOptionsJSON),
    PublicKeyCredential.parseCreationOptionsFromJSON(register.value.publicKey as PublicKeyCredentialCreationOptionsJSON),
  ];
  for (const options of parsed) {
    ok(options.challenge instanceof ArrayBuffer, "the challenge is not an ArrayBuffer");
  }
  ok(browserPasskey().supported(), "this browser is not supported");
});

test("a browser without the parse functions is not supported", () => {
  const answer = () => Promise.resolve(null);
  same(browserPasskey({ get: answer, create: answer }).supported(), false, "with neither");
  same(browserPasskey({ parseRequest: (j) => j, get: answer, create: answer }).supported(), false, "with one");
  same(browserPasskey(browser(answer)).supported(), true, "with both");
});

test("get hands back the credential as JSON", async () => {
  const port = browserPasskey(browser(() => Promise.resolve({ toJSON: () => ({ id: "c1" }) })));
  same(await port.get({}, signal), { kind: "credential", credential: { id: "c1" } }, "get");
  same(await port.create({}, signal), { kind: "credential", credential: { id: "c1" } }, "create");
});

test("closing the prompt is a cancel", async () => {
  for (const name of ["NotAllowedError", "AbortError"]) {
    same(await browserPasskey(rejecting(new DOMException("", name))).get({}, signal), { kind: "cancelled" }, name);
  }
  same(await browserPasskey(browser(() => Promise.resolve(null))).get({}, signal), { kind: "cancelled" }, "null");
  same(await browserPasskey(browser(() => Promise.resolve(null))).create({}, signal), { kind: "cancelled" }, "null from create");
});

test("a browser that refuses this address is unsupported", async () => {
  same(await browserPasskey(rejecting(new DOMException("", "SecurityError"))).get({}, signal), { kind: "unsupported" }, "SecurityError");
  same(
    await browserPasskey(rejecting(new DOMException("The RP ID is not allowed", "UnknownError"))).get({}, signal),
    { kind: "unsupported" },
    "the RP ID named",
  );
  same(
    await browserPasskey(rejecting(new DOMException("This relying party refused", "InvalidStateError"))).create({}, signal),
    { kind: "unsupported" },
    "the relying party named, checked before the other names",
  );
});

test("a device that already holds a passkey is a duplicate", async () => {
  const port = browserPasskey(rejecting(new DOMException("", "InvalidStateError")));
  same(await port.create({}, signal), { kind: "duplicate" }, "create");
  same(await port.get({}, signal), { kind: "failed" }, "get");
});

test("a browser that cannot make this kind of passkey is unsupported", async () => {
  for (const name of ["NotSupportedError", "ConstraintError"]) {
    same(await browserPasskey(rejecting(new DOMException("", name))).create({}, signal), { kind: "unsupported" }, name);
  }
});

test("any other browser error is failed, never thrown", async () => {
  for (const error of [new Error("boom"), new DOMException("", "UnknownError"), "not even an error"]) {
    const port = browserPasskey(rejecting(error));
    same(await port.get({}, signal), { kind: "failed" }, `get: ${String(error)}`);
    same(await port.create({}, signal), { kind: "failed" }, `create: ${String(error)}`);
  }
  const unparsable: PasskeyBrowser = {
    ...browser(() => Promise.resolve(null)),
    parseRequest: () => {
      throw new TypeError("bad options");
    },
  };
  same(await browserPasskey(unparsable).get({}, signal), { kind: "failed" }, "options the browser cannot read");
});
