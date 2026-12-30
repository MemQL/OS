// The pages about who has the instance, where one person owns it: what holds
// for every step of every one of them.
import { test, ok, same } from "./harness";
import { drawAt, noSideways, primaries, stateAt, supplied, targets, teamView, unstage, TEAM_CONTENTS } from "./fixtures";
import { parseView } from "../src/view";
import { shownAt, type Refusals } from "../src/flow/team/common";
import { END_REFUSALS, MANAGER_REFUSALS, MANAGER_STEPS, TAKE_PLACE_REFUSALS, TAKE_PLACE_STEPS } from "../src/flow/team/manager";
import { LEAVE_REFUSALS, LEAVE_STEPS } from "../src/flow/team/leave";
import { WAY_BACK_REFUSALS, WAY_BACK_STEPS } from "../src/flow/team/wayback";
import { HAND_ON_REFUSALS, HAND_ON_STEPS, TAKE_ON_REFUSALS, TAKE_ON_STEPS } from "../src/flow/team/handon";

/** Each page: its steps, what it says to a refusal, and every code that Identity refuses its calls with. */
const PAGES: Record<string, { steps: string[]; refusals: Refusals; codes: string }> = {
  "identity/ownership": {
    steps: HAND_ON_STEPS,
    refusals: HAND_ON_REFUSALS,
    codes: "account_suspended address_in_use address_not_shown handover_own_team invitation_not_sent",
  },
  "identity/accept-owner": {
    steps: TAKE_ON_STEPS,
    refusals: TAKE_ON_REFUSALS,
    codes: "handover_answer_missing handover_manager_missing manager_there manager_suspended role_missing role_unknown role_not_yours_to_give removal_not_brought_in roles_look_again account_suspended address_in_use address_not_shown ownership_not_changed ownership_uncertain",
  },
  "identity/manager": {
    steps: MANAGER_STEPS,
    refusals: MANAGER_REFUSALS,
    codes: "manager_not_yours manager_address_missing manager_no_letters manager_offer_open manager_offer_too_soon manager_there manager_suspended manager_own manager_not_on_team manager_none manager_offer_none manager_unavailable address_not_shown invitation_not_sent person_session_required passkey_refused passkey_ended roles_look_again",
  },
  "identity/accept-manager": {
    steps: TAKE_PLACE_STEPS,
    refusals: TAKE_PLACE_REFUSALS,
    codes: "manager_offer_over manager_address_in_use manager_there manager_not_on_team manager_own manager_suspended address_not_shown manager_name_missing manager_unavailable passkey_refused passkey_ended roles_look_again",
  },
  "identity/leave": {
    steps: LEAVE_STEPS,
    refusals: LEAVE_REFUSALS,
    codes: "leaving_owner leaving_not_on_team leaving_unavailable person_session_required passkey_ended passkey_refused roles_look_again",
  },
  "identity/way-back": {
    steps: WAY_BACK_STEPS,
    refusals: WAY_BACK_REFUSALS,
    codes: "manager_required person_session_required way_back_no_letters way_back_too_soon way_back_older_node way_back_too_early way_back_owner_returns way_back_over way_back_unavailable passkey_ended passkey_refused ownership_uncertain",
  },
};
/** Codes of a page that mean something else in another of its acts. */
const ELSEWHERE: [screen: string, refusals: Refusals, codes: string][] = [
  ["identity/manager", END_REFUSALS, "manager_suspended role_missing role_unknown removal_not_brought_in roles_look_again passkey_refused manager_none manager_not_yours"],
];

test("every page about who has the instance has the steps that its flow goes to, and no others", () => {
  same(Object.keys(PAGES), Object.keys(TEAM_CONTENTS), "the pages");
  for (const [screen, { steps }] of Object.entries(PAGES)) {
    same(TEAM_CONTENTS[screen]!.steps.map((s) => s.id).sort(), [...steps].sort(), screen);
  }
});

test("every code that a call about the team is refused with has a sentence that says what to do", () => {
  for (const [screen, { refusals, codes }] of Object.entries(PAGES)) {
    same(codes.split(" ").sort(), Object.keys(refusals).sort(), `the codes of ${screen}`);
  }
  for (const [screen, refusals, codes] of [...Object.entries(PAGES).map(([screen, page]) => [screen, page.refusals, page.codes] as const), ...ELSEWHERE]) {
    for (const code of codes.split(" ")) {
      const [step, notice] = shownAt(refusals, code) ?? ["", ""];
      const text = TEAM_CONTENTS[screen]!.steps.find((s) => s.id === step)?.notices?.find((n) => n.id === notice)?.text ?? "";
      ok(text.split(" ").length >= 6 && /[.!]$/.test(text), `${screen}: ${code} says “${text}” at ${step}`);
    }
  }
});

test("no page about the team has an older title or another word for an agent provider", () => {
  for (const [screen, contents] of Object.entries(TEAM_CONTENTS)) {
    const text = JSON.stringify(contents);
    for (const older of ["Instance Owner", "Organization Owner", "Viewer", "Developer", "assistant", "administrator", "—"]) ok(!text.includes(older), `${screen} says ${older}`);
  }
});

test("nothing on the pages about the team is red or green", () => {
  for (const [screen, contents] of Object.entries(TEAM_CONTENTS)) {
    for (const step of contents.steps) same((step.notices ?? []).filter((n) => n.tone !== "refusal").map((n) => n.id), [], `${step.id} of ${screen}`);
  }
});

test("a refusal on these pages is read out at once, and only their loading has shapes", () => {
  const { view } = parseView(teamView("identity/way-back"));
  const { host } = drawAt(view, { ...stateAt("manager", "way-back-too-soon"), ...supplied(view, "manager") }, 320);
  same(host.querySelector(".mi-notice")?.getAttribute("role"), "alert", "the role");
  unstage();
  for (const [screen, contents] of Object.entries(TEAM_CONTENTS)) ok(contents.steps.some((s) => s.id === "reading") && !contents.steps.some((s) => s.id === "loading"), screen);
});

test("every step of the pages about the team fits a phone and a desk, with one filled button at most", () => {
  for (const screen of Object.keys(TEAM_CONTENTS)) {
    const { view, fellBack } = parseView(teamView(screen));
    ok(!fellBack, screen);
    for (const step of view.contents.steps) {
      for (const width of [320, 1280]) {
        for (const notice of [undefined, ...(step.notices ?? []).map((n) => n.id)]) {
          const { host } = drawAt(view, { ...stateAt(step.id, notice), ...supplied(view, step.id) }, width);
          const name = `${screen} ${step.id} at ${width}`;
          noSideways(name, host, width);
          targets(name, host);
          same(primaries(host).length, step.busy ? 0 : 1, `filled buttons of ${name}`);
          unstage();
        }
      }
    }
  }
});

test("fifty people with long names, and nobody at all, fit a phone", () => {
  const { view } = parseView(teamView("identity/manager"));
  const long = "Wolfeschlegelsteinhausenbergerdorff".repeat(3);
  for (const items of [[], Array.from({ length: 50 }, (_, i) => ({ id: `p${i}`, label: i % 2 ? long : "", note: `${long}@example.test`, marks: [long] }))]) {
    for (const step of ["choose", "roles", "people", "end-confirm"]) {
      const { host } = drawAt(view, { ...stateAt(step), ...supplied(view, step), facts: { manager: long, "manager-is": long }, items }, 320);
      noSideways(`${step} with ${items.length}`, host, 320);
      targets(`${step} with ${items.length}`, host);
      unstage();
    }
  }
});
