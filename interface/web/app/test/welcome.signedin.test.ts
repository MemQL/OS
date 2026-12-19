// The welcome as a signed-in person meets it, from home's cards and from
// Your look: the first visit's steps with no opening, or a check-in; the way
// back the page names; and a result that says so only once the page has
// saved it, with the notice in its place and Try again when it was not.
import { test, ok, same } from "./harness";
import { settled } from "./fakes";
import { button, heading, knownIn, pick, press, run, said, served, words } from "./welcome.stage";
import type { SignedIn } from "../src/welcome/main";
import type { Result } from "../src/welcome/rules";

/** A page's save that answers when the test says: each result handed to it, and a way to answer the latest. */
function pageSave(back: string) {
  const results: Result[] = [];
  let answer: (notice?: string) => void = () => {};
  const signedIn: SignedIn = {
    back,
    save(result) {
      results.push(result);
      return new Promise<string | undefined>((resolve) => (answer = resolve));
    },
  };
  return { signedIn, results, answer: (notice?: string) => answer(notice) };
}

/** Whether a person can see the element: not hidden, nor kept in its place unseen. */
const seen = (el: Element | null | undefined) => !!el && el.checkVisibility({ visibilityProperty: true });
/** The button with these words, seen or kept unseen. */
const any = (host: HTMLElement, text: string) => [...host.querySelectorAll("button")].find((b) => words(b) === text);
const busy = (b: HTMLElement | undefined) => b?.getAttribute("aria-busy") === "true";
const held = (b: HTMLElement | undefined) => b?.getAttribute("aria-disabled") === "true";

test("welcome signed in: the first visit's steps with no opening, Not now for I already have an account, and the way back the page names", async () => {
  const doc = await served();
  const page = pageSave("Back to Your look");
  const w = run(doc, { signedIn: page.signedIn });
  try {
    await settled();
    ok(!w.host.querySelector(".mw-opening"), "an opening");
    same(words(heading(w.host)), "Pick the one you like best.", "it opens at a step");
    same(document.activeElement, heading(w.host), "the focus: it takes the place of a screen");
    same(said(w.host, ".mw-count"), "Pick 1 of 3", "the progress, in a first visit's words");
    same(said(w.host, ".mw-what"), "The same screen, in each colour.", "the first step: the colour");
    same(said(w.host, ".mw-status"), "Pick 3 to continue.", "the status, in a first visit's words");
    ok(button(w.host, "Not now"), "no Not now");
    ok(!button(w.host, "I already have an account"), "I already have an account, signed in");
    ok(!button(w.host, "← Back"), "Back at the first step, with no opening to go back to");

    pick(w.host, 1);
    same(said(w.host, ".mw-count"), "Pick 2 of 3", "the progress at the second step");
    ok(button(w.host, "Not now"), "no Not now at the second step");
    pick(w.host, 0);
    pick(w.host, 0);

    // The result is handed to the page, and says nothing until it is saved.
    same(page.results.length, 1, "the results handed to the page");
    same(page.results[0]!.picks.map((p) => p.step), ["colour", "style", "layout"], "the picks handed over");
    same(page.results[0]!.kit, doc.kits[1]!.id, "the kit picked");
    ok(!seen(heading(w.host)) && !seen(w.host.querySelector(".mw-line")), "the headline is said before the save answers");
    const back = any(w.host, "Back to Your look");
    ok(back && busy(back), "the way back is not busy while it saves");
    ok(held(any(w.host, "Keep going")), "Keep going is not held while it saves");
    back.click();
    same(w.outcomes, [], "the way back ends the visit before the save answers");

    page.answer();
    await settled();
    same(words(heading(w.host)), "That’s enough to start.", "the first visit's headline, once saved");
    same(said(w.host, ".mw-line"), `${doc.brand} will draw your screens like this. Keep going if you want it sharper.`, "the first visit's line");
    ok(seen(heading(w.host)), "the headline, once saved");
    same(document.activeElement, heading(w.host), "the focus, once saved");
    ok(!busy(any(w.host, "Back to Your look")), "the way back is busy once saved");
    ok(!button(w.host, "Continue"), "Continue, signed in");

    // Keeping going and stopping again saves the newer result.
    press(w.host, "Keep going");
    same(said(w.host, ".mw-count"), "Pick 4", "the progress past three");
    ok(!button(w.host, "Not now"), "Not now past three picks");
    press(w.host, "Done");
    same(page.results.length, 2, "the newer result handed to the page");
    ok(!seen(heading(w.host)), "the headline is said before the newer save answers");
    page.answer();
    await settled();
    ok(seen(heading(w.host)), "the headline once the newer save answers");
    press(w.host, "Back to Your look");
    same(w.outcomes, [{ kind: "back" }], "the end");
  } finally {
    w.stop();
  }

  const put = run(doc, { signedIn: pageSave("Back to home").signedIn });
  try {
    press(put.host, "Not now");
    same(put.outcomes, [{ kind: "notNow" }], "the end after Not now");
  } finally {
    put.stop();
  }
});

test("welcome signed in: a check-in says Updated., and which combination is the person's, only once saved; a save that fails says so in place, offers Try again, and going back leaves it", async () => {
  const doc = await served();
  const known = knownIn(doc);
  const page = pageSave("Back to home");
  const w = run(doc, { later: known, signedIn: page.signedIn });
  try {
    await settled();
    same(said(w.host, ".mw-count"), "Check-in: pick 1 of 3", "a check-in's progress");
    pick(w.host, 0);
    pick(w.host, 0);
    pick(w.host, 0);
    same(page.results.length, 1, "the result handed to the page");
    ok(!seen(heading(w.host)), "Updated. is said before the save answers");
    const yours = w.host.querySelector(".mw-yours");
    ok(yours && !seen(yours), `while it saves: ${yours?.textContent}`);
    ok(busy(any(w.host, "Back to home")), "the way back is not busy while it saves");

    page.answer("Your picks weren't saved. Try again.");
    await settled();
    same(words(heading(w.host)), "Your picks weren't saved. Try again.", "the notice, in the headline's place");
    ok(seen(heading(w.host)), "the notice is not seen");
    same(document.activeElement, heading(w.host), "the focus, on the notice");
    ok(!seen(w.host.querySelector(".mw-line")), "the line under Updated., when not saved");
    ok(!seen(yours), `after a failed save: ${yours.textContent}`);
    const again = button(w.host, "Try again");
    ok(again && again.dataset.weight === "primary", "Try again, the primary action");
    same(button(w.host, "Back to home")?.dataset.weight, "secondary", "the way back's weight beside Try again");

    again.click();
    same(page.results.length, 2, "the result handed to the page again");
    ok(busy(button(w.host, "Try again")), "Try again is not busy while it saves");
    same(words(heading(w.host)), "Your picks weren't saved. Try again.", "the notice while it tries again");
    page.answer("Can't reach the instance. Check your connection, then try again.");
    await settled();
    same(words(heading(w.host)), "Can't reach the instance. Check your connection, then try again.", "the notice of the second failure");

    press(w.host, "Try again");
    page.answer();
    await settled();
    same(words(heading(w.host)), "Updated.", "the headline once saved");
    same(said(w.host, ".mw-line"), "From now on, your screens follow these picks.", "the line once saved");
    ok(seen(yours) && /^Yours is combination [\d,]+ of [\d,]+\. Change it any time\.$/.test(yours.textContent ?? ""), `the combination's line once saved: ${yours.textContent}`);
    ok(!button(w.host, "Try again"), "Try again once saved");
    same(button(w.host, "Back to home")?.dataset.weight, "primary", "the way back's weight once saved");
    press(w.host, "Back to home");
    same(w.outcomes, [{ kind: "back" }], "the end");
  } finally {
    w.stop();
  }

  // Going back from a save that failed: nothing more is saved, and the visit ends.
  const left = pageSave("Back to home");
  const l = run(doc, { later: known, signedIn: left.signedIn });
  try {
    pick(l.host, 0);
    pick(l.host, 0);
    pick(l.host, 0);
    left.answer("Something went wrong on our side. Try again in a moment.");
    await settled();
    press(l.host, "Back to home");
    same(l.outcomes, [{ kind: "back" }], "the end");
    same(left.results.length, 1, "the saves");
  } finally {
    l.stop();
  }
});

test("welcome: edit the current combination directly, preview, cancel or keep only the fields changed", async () => {
  const doc = await served(), known = knownIn(doc), page = pageSave("Back to home");
  const w = run(doc, {later: known, signedIn: page.signedIn});
  try {
    await settled();
    const field = (name:string) => w.host.querySelector<HTMLSelectElement>(`select[name="${name}"]`)!;
    press(w.host, "Edit look");
    same(field("look").value,known.look,"present look");
    same(field("kit").value,known.kit,"present palette");
    same(field("look").options.length,doc.looks.length,"all looks at once");
    press(w.host,"MemQL Classic");
    same(field("look").value,"classic","classic look");
    same(field("kit").value,"graphite","classic palette");
    same(field("density").value,"compact","compact settings");
    press(w.host,"Cancel");
    same(page.results.length,0,"no change");
    press(w.host,"Edit look");
    same(field("look").value,known.look,"cancel reverts");
    field("density").value="roomy";
    field("density").dispatchEvent(new Event("change",{bubbles:true}));
    press(w.host,"Save changes");
    same(page.results.length,1,"one save");
    same(page.results[0]?.picks.map(x=>x.step),["room"],"only spacing");
    same(page.results[0]?.density,"roomy","new spacing");
    same(page.results[0]?.kit,known.kit,"kept palette");
    page.answer(); await settled();
    ok(button(w.host,"Back to home"),"way back");
  } finally { w.stop(); }
});

test("welcome: direct edits preserve a saved layout, respect custom colors and handle failed saves",async()=>{
 const doc=await served();
 doc.kits=doc.kits.slice(0,1);
 const known=knownIn(doc);
 known.taste.ways.signin=doc.kinds.find(k=>k.id==="signin")!.ways[1]!.id;
 known.taste.looks[known.look]=2;
 const page=pageSave("Back to home");
 const w=run(doc,{signedIn:{...page.signedIn,current:known,applied:known}});
 try {
   await settled();press(w.host,"Edit look");
   press(w.host,"MemQL Classic");press(w.host,"Save changes");
   same(page.results[0]?.kit,doc.kits[0]?.id,"account palette");
   same(page.results[0]?.taste,known.taste,"prior preferences");
   page.answer("Not saved");
   await settled();
   same(said(w.host,".mw-editor [role=status]"),"Not saved","failure");
   press(w.host,"Save changes");
   same(page.results[0],page.results[1],"retry exactly once");
   page.answer();await settled();
   press(w.host,"Back to home");
   same(w.outcomes,[{kind:"back"}],"back");
 } finally{w.stop();}
});

test("welcome: a suggestion takes a preview and an explicit save, with no customer data in the request", async () => {
  const doc = await served(), known = knownIn(doc), page = pageSave("Back");
  const w = run(doc, {
    later: known, signedIn: page.signedIn,
    suggest: async input => {
      same(Object.keys(input).sort(), ["current", "kits", "looks", "request"], "only appearance and request");
      same(Object.keys(input.current).sort(), ["density", "kit", "look"], "no saved history");
      same(input.request, "Classic", "explicit request");
      return {look: "classic", kit: "graphite", density: "compact"};
    },
  });
  try {
    await settled();
    press(w.host, "Edit look");
    const field = w.host.querySelector<HTMLSelectElement>("select[name=look]")!;
    const requestBox=w.host.querySelector<HTMLInputElement>(".mw-ask input")!;
    press(w.host,"Suggest");
    same(requestBox.getAttribute("aria-invalid"),"true","empty suggestion");
    requestBox.value = "Classic";
    requestBox.dispatchEvent(new Event("input",{bubbles:true}));
    ok(!requestBox.hasAttribute("aria-invalid"),"corrected suggestion");

    press(w.host, "Suggest");
    await settled();
    same(field.value, known.look, "draft unchanged");
    press(w.host, "Use suggestion");
    same(field.value, "classic", "draft updated");
    same(page.results.length, 0, "no save without explicit action");
    press(w.host, "Save changes");
    same(page.results.length, 1, "one save");
    page.answer();
    await settled();
  } finally { w.stop(); }
});

test("welcome: unavailable, malformed, stale or interrupted answers leave the manual editor working", async () => {
  const doc = await served(), known = knownIn(doc);
  for (const mode of ["off", "missing", "extra", "late", "cancel", "refused", "stop"]) {
    let send: (answer: unknown) => void = () => {};
    let aborted = false;
    const w = run(doc, {later: known, suggest: mode === "off" ? undefined : async (_, signal) => {
      signal.onabort = () => { aborted = true; };
      if (mode === "refused") throw Error("offline");
      return new Promise(resolve => {send = resolve;});
    }});
    try {
      await settled();
      press(w.host, "Edit look");
      if (mode === "off") {
        ok(!button(w.host, "Suggest"), "off by default");
        continue;
      }
      const input = w.host.querySelector<HTMLInputElement>(".mw-ask input")!;
      input.value = "Classic";
      const field = w.host.querySelector<HTMLSelectElement>("select[name=look]")!;
      press(w.host, "Suggest");
      if (mode === "late") {
        field.value = "square";
        field.dispatchEvent(new Event("change", {bubbles:true}));
      }
      if (mode === "cancel") press(w.host, "Cancel");
      if (mode === "stop") w.stop();
      if (["late", "cancel", "stop"].includes(mode)) ok(aborted, mode);
      send({look: "classic", kit: mode === "missing" ? "unknown" : "graphite", density: "compact", ...(mode === "extra" && {route:"other"})});
      await settled();
      ok(!button(w.host, "Use suggestion"), mode);
      same(field.value, mode === "late" ? "square" : known.look, mode);
      if (!["stop","cancel"].includes(mode)) press(w.host, "MemQL Classic");
    } finally { if (mode !== "stop") w.stop(); }
  }
});
