// The address of each kind of workspace screen, and the screen of each
// address: one for one, by identifiers only.
import { test, ok, same } from "./harness";
import { addressOf, parentOf, screenAt, secretKinds } from "../src/flow/address";
import type { Target } from "../src/flow/destinations";

const record = (recordType: string, recordId: string) => ({ recordType, recordId });
const templates = { app: "campaigns", place: "template", list: "templatesForAccount.list" };
const letter = { ...templates, record: record("template", "a1"), recordLabel: "Letter" };

// Each kind of screen, as the page reaches it, and its address.
const screens: [string, Target, string][] = [
  ["app page", { app: "campaigns" }, "/apps/campaigns"],
  ["compare", { app: "campaigns", compare: true }, "/apps/campaigns/~compare"],
  ["owner settings", { app: "identity", ownership: true, reminder: true }, "/apps/identity/~ownership"],
  ["measurement", { app: "interface", measurement: true }, "/apps/interface/~measurement"],
  ["protected workflows", { app: "campaigns", protected: true }, "/apps/campaigns/~protected"],
  ["a protected workflow", { app: "campaigns", protected: true, task: "campaigns.links" }, "/apps/campaigns/~protected/campaigns.links"],
  ["a kind, on its list", templates, "/apps/campaigns/template"],
  ["a kind whose list is not drawn", { app: "wholesale", place: "application" }, "/apps/wholesale/application"],
  ["a kind's create", { ...templates, task: "change.create" }, "/apps/campaigns/template/change.create"],
  ["a kind's consequences", { ...templates, sensitive: true }, "/apps/campaigns/template/~consequences"],
  [
    "a kind's change with consequences",
    { ...templates, sensitive: true, task: "change.discard" },
    "/apps/campaigns/template/~consequences/change.discard",
  ],
  [
    "a kind's list explained",
    { app: "campaigns", place: "audience", list: "audiences.list", explain: true },
    "/apps/campaigns/audience/~explain",
  ],
  ["a page", { app: "fleet", place: "settings" }, "/apps/fleet/settings"],
  ["a page's task", { app: "fleet", place: "settings", task: "fleetSettings.read" }, "/apps/fleet/settings/fleetSettings.read"],
  [
    "a page's task explained",
    { app: "fleet", place: "settings", task: "fleetSettings.read", explain: true },
    "/apps/fleet/settings/fleetSettings.read/~explain",
  ],
  ["a page's workflow", { app: "campaigns", place: "linkKeys", task: "campaigns.linkKeys" }, "/apps/campaigns/linkKeys/campaigns.linkKeys"],
  ["a page's consequences", { app: "identity", place: "profile", sensitive: true }, "/apps/identity/profile/~consequences"],
  [
    "a page's change with consequences",
    { app: "identity", place: "profile", sensitive: true, task: "clearMyAvatar.remove" },
    "/apps/identity/profile/~consequences/clearMyAvatar.remove",
  ],
  ["record page", letter, "/apps/campaigns/template/a1"],
  ["record action", { ...letter, task: "change.publish" }, "/apps/campaigns/template/a1/change.publish"],
  ["record consequences", { ...letter, sensitive: true }, "/apps/campaigns/template/a1/~consequences"],
  [
    "record change with consequences",
    { ...letter, sensitive: true, task: "change.archive" },
    "/apps/campaigns/template/a1/~consequences/change.archive",
  ],
  ["record workflows", { ...letter, protected: true }, "/apps/campaigns/template/a1/~protected"],
  [
    "record workflow",
    { ...letter, protected: true, task: "campaigns.share" },
    "/apps/campaigns/template/a1/~protected/campaigns.share",
  ],
  [
    "explained record projection",
    { ...letter, task: "templateById.read", explain: true },
    "/apps/campaigns/template/a1/templateById.read/~explain",
  ],
];

test("MI7 each kind of screen has one address, and it names that screen", () => {
  for (const [kind, target, path] of screens) {
    same(addressOf(target, "self"), path + "?account=self", kind);
    const at = screenAt(path, "?account=self");
    ok(at?.target, kind + ": no screen at " + path);
    same(at.account, "self", kind + " account");
    same(addressOf(at.target, "self"), path + "?account=self", kind + " again");
  }
  same(addressOf({ app: "campaigns" }, "a b&c"), "/apps/campaigns?account=a%20b%26c", "an account's characters");
  same(screenAt("/apps/campaigns", "?account=a%20b%26c")?.account, "a b&c", "the account read back");
  // An address names a kind or a page by its ID, a record by its kind and
  // ID, and an action by its own: what offers them tells which is which, and
  // which list a kind is drawn from.
  same(screenAt("/apps/campaigns/template/a1/~consequences", "?account=self")?.target, {
    app: "campaigns",
    place: "template",
    record: record("template", "a1"),
    sensitive: true,
  }, "a record's address");
  same(screenAt("/apps/campaigns/template", "?account=self")?.target, { app: "campaigns", place: "template" }, "a kind's address");
  same(screenAt("/apps/campaigns/audience/~explain", "?account=self")?.target, {
    app: "campaigns",
    place: "audience",
    explain: true,
  }, "a kind's explained list");
  same(screenAt("/apps/fleet/settings/fleetSettings.read", "?account=self")?.target, {
    app: "fleet",
    place: "settings",
    task: "fleetSettings.read",
  }, "a page's task");
  for (const path of ["/apps", "/apps/"]) same(screenAt(path, "?account=self"), { account: "self" }, "Home at " + path);
});

test("MI7 a path that is not exactly a screen's address names none", () => {
  const none: [string, string][] = [
    ["/apps/campaigns", ""],
    ["/apps/campaigns", "?account="],
    ["/apps/campaigns/", "?account=self"],
    ["/apps//campaigns", "?account=self"],
    ["/apps/camp%61igns", "?account=self"],
    ["//elsewhere.example/apps/campaigns", "?account=self"],
    ["/apps/campaigns/template/a1/change.publish/more", "?account=self"],
    ["/apps/campaigns/template/a%31", "?account=self"],
    ["/apps/campaigns/a.b", "?account=self"],
    ["/apps/campaigns/~consequences", "?account=self"],
    ["/apps/campaigns/~explain", "?account=self"],
    ["/apps/campaigns/template/a1/~explain", "?account=self"],
    ["/apps/campaigns/template/~consequences/~explain", "?account=self"],
    ["/apps/campaigns/template/~explain/change.create", "?account=self"],
    ["/apps/campaigns/template/~protected", "?account=self"],
    ["/apps/campaigns/linkKeys/~protected/campaigns.linkKeys", "?account=self"],
    ["/apps/campaigns/template/a1/~protected/~explain", "?account=self"],
    ["/apps/campaigns/~protected/~consequences", "?account=self"],
    ["/apps/campaigns/~compare/change.create", "?account=self"],
    ["/apps/campaigns/template/~compare", "?account=self"],
    ["/apps/campaigns/~ownership", "?account=self"],
    ["/apps/identity/~measurement", "?account=self"],
    ["/apps/campaigns/~consequences/template", "?account=self"],
    ["/apps/campaigns/%E0%A4%A", "?account=self"],
    ["/apps/campaigns/brand kit", "?account=self"],
    ["/appsx/campaigns", "?account=self"],
    ["/deployables", "?account=self"],
    ["/", "?account=self"],
  ];
  for (const [path, search] of none) same(screenAt(path, search), undefined, path + search);
});

test("MI7 a subject's words no longer make an address", () => {
  // Addresses once named a subject in words, its spaces, dots and tildes
  // escaped. None of those parses now, and a subject is never written.
  for (const path of [
    "/apps/branding/brand%20kit",
    "/apps/fleet/fleet%20settings",
    "/apps/fleet/fleet%20settings/fleetSettings.read",
    "/apps/campaigns/a%2Eb%20%7Ec%2Fd%25/x.y",
    "/apps/interface/account%20appearance/~consequences",
  ])
    same(screenAt(path, "?account=self"), undefined, path);
  const old = { app: "branding", subject: "brand kit" } as Target;
  same(addressOf(old, "self"), "/apps/branding?account=self", "a subject written out");
  // Words that are no kind's or page's identifier are never written out either.
  for (const place of ["brand kit", "a.b", "x/y", "~compare"])
    same(addressOf({ app: "branding", place, task: "x.y" }, "self"), "/apps/branding?account=self", "written: " + place);
});

test("MI7 secret records have no address of their own", () => {
  for (const kind of ["invitation", "pairing", "setup", "exchange"]) ok(secretKinds.includes(kind), "unlisted: " + kind);
  const list = { app: "fleet", place: "machine", list: "fleetMachines.list" };
  for (const kind of secretKinds) {
    const secret = { ...list, record: record(kind, "k7Q2"), recordLabel: "Hidden" };
    same(addressOf(secret, "self"), "/apps/fleet/machine?account=self", kind);
    same(addressOf({ ...secret, task: "x.y" }, "self"), "/apps/fleet/machine?account=self", kind + " action");
    same(screenAt("/apps/fleet/" + kind + "/k7Q2", "?account=self"), undefined, kind + " address");
  }
  // An identifier that is not one of the page's own is never written out.
  for (const r of [record("machine", "a.b"), record("machine", "x/y"), record("ma chine", "a1"), record("machine", "")])
    same(addressOf({ ...list, record: r }, "self"), "/apps/fleet/machine?account=self", JSON.stringify(r));
});

test("MI7 the screen above each screen leads up to Home", () => {
  let t: Target | undefined = { ...letter, sensitive: true, task: "change.archive" };
  const chain: string[] = [];
  while (t) {
    chain.push(addressOf(t, "self"));
    t = parentOf(t);
  }
  same(
    chain,
    [
      "/apps/campaigns/template/a1/~consequences/change.archive?account=self",
      "/apps/campaigns/template/a1/~consequences?account=self",
      "/apps/campaigns/template/a1?account=self",
      "/apps/campaigns/template?account=self",
      "/apps/campaigns?account=self",
    ],
    "up from a record's change",
  );
  same(parentOf({ ...letter }), templates, "a record's name goes too, and its kind keeps its list");
  same(parentOf({ ...templates, task: "change.create" }), templates, "a kind's create");
  same(parentOf({ ...templates, sensitive: true }), templates, "a kind's consequences");
  same(parentOf(templates), { app: "campaigns" }, "a kind");
  same(parentOf({ app: "fleet", place: "settings", task: "fleetSettings.read" }), { app: "fleet", place: "settings" }, "a page's task");
  same(parentOf({ app: "fleet", place: "settings" }), { app: "fleet" }, "a page");
  same(parentOf({ app: "identity", ownership: true, reminder: true }), { app: "identity" }, "owner settings");
  same(parentOf({ app: "campaigns", compare: true }), { app: "campaigns" }, "compare");
  same(parentOf({ app: "campaigns", protected: true, task: "campaigns.links" }), { app: "campaigns", protected: true }, "a workflow");
  same(parentOf({ app: "campaigns", place: "audience", list: "audiences.list", explain: true }), {
    app: "campaigns",
    place: "audience",
    list: "audiences.list",
  }, "an explanation");
  same(parentOf({ app: "interface", measurement: true }), undefined, "measurement");
  same(parentOf({ app: "campaigns" }), undefined, "an app");
});
