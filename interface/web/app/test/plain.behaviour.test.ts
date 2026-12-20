// How the plain way to draw answers a person and the flow.
import { test, ok, same } from "./harness";
import { drawAt, everyView, primaries, role, stateAt, unstage, viewOf } from "./fixtures";
import { show } from "../src/flow/flow";
import { stage, type Drawn } from "./fixtures";
import { plain } from "../src/draw/plain/plain";
import { parts } from "./fixtures";
import { rolesOf } from "../src/view";

test("plain reports a press once, with what was typed", () => {
  try {
    const { host, acts } = drawAt(viewOf("add-passkey", 0, "quiet", "neutral"), stateAt("start"), 1280);
    const input = host.querySelector<HTMLInputElement>("#label");
    ok(input, "no #label");
    input.value = "My Mac";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    primaries(host)[0]!.click();
    same(acts, [{ does: "passkeyCreate", values: { label: "My Mac" } }], "calls of act");
  } finally {
    unstage();
  }
});

test("plain holds a held action", () => {
  try {
    const view = viewOf("sign-in", 0, "quiet", "neutral");
    const { host, acts, drawing } = drawAt(view, { ...stateAt("start"), held: true }, 1280);
    let button = primaries(host)[0]!;
    same(button.getAttribute("aria-disabled"), "true", "aria-disabled when held");
    button.click();
    same(acts.length, 0, "calls of act when held");
    drawing.update({ ...stateAt("start"), busy: true });
    button = primaries(host)[0]!;
    same(button.getAttribute("aria-disabled"), "true", "aria-disabled when busy");
    button.click();
    same(acts.length, 0, "calls of act when busy");
    drawing.update(stateAt("start"));
    button = primaries(host)[0]!;
    ok(!button.hasAttribute("aria-disabled"), "aria-disabled once released");
    button.click();
    same(acts.length, 1, "calls of act once released");
  } finally {
    unstage();
  }
});

test("plain marks a busy step and moves focus to the title", () => {
  try {
    const { host, drawing } = drawAt(viewOf("sign-in", 0, "quiet", "neutral"), stateAt("start"), 1280);
    ok(!host.querySelector("main")!.hasAttribute("aria-busy"), "main is busy at start");
    drawing.update({ ...stateAt("waiting"), busy: true });
    same(host.dataset.step, "waiting", "data-step");
    same(host.querySelector("main")!.getAttribute("aria-busy"), "true", "aria-busy");
    const title = role(host, "title")!;
    same(title.tagName, "H1", "the title's element");
    same(title.getAttribute("tabindex"), "-1", "the title's tabindex");
    ok(document.activeElement === title, `focus is on ${document.activeElement?.tagName}`);
  } finally {
    unstage();
  }
});

test("plain shows what the state holds in a field", () => {
  try {
    const view = viewOf("add-passkey", 0, "quiet", "neutral");
    const { host, drawing } = drawAt(view, { ...stateAt("start"), values: { label: "My Mac" } }, 1280);
    same(host.querySelector<HTMLInputElement>("#label")!.value, "My Mac", "value at mount");
    drawing.update({ ...stateAt("start"), values: { label: "Work laptop" } });
    same(host.querySelector<HTMLInputElement>("#label")!.value, "Work laptop", "value after update");
    const input = host.querySelector<HTMLInputElement>("#label")!;
    same(input.getAttribute("autocomplete"), "off", "autocomplete");
    const hint = document.getElementById(input.getAttribute("aria-describedby") ?? "");
    same(hint?.textContent, view.contents.steps[0]!.fields![0]!.hint, "the hint");
  } finally {
    unstage();
  }
});

test("plain draws an inert preview", () => {
  try {
    const { host } = drawAt(viewOf("sign-in", 0, "quiet", "neutral"), stateAt("start"), 1280, { inert: true });
    ok(host.hasAttribute("inert"), "the host is not inert");
  } finally {
    unstage();
  }
});

test("plain gives the host back when destroyed", () => {
  try {
    const { host, drawing } = drawAt(viewOf("sign-in", 0, "quiet", "neutral"), stateAt("start"), 1280, { inert: true });
    drawing.destroy();
    same(host.childNodes.length, 0, "children left");
    same([...host.attributes].map((a) => a.name), ["style"], "attributes left");
    same(host.style.length, 1, "properties left");
  } finally {
    unstage();
  }
});

test("plain works under the page's policy", async () => {
  const seen: string[] = [];
  const listen = (e: SecurityPolicyViolationEvent) => seen.push(`${e.violatedDirective} ${e.blockedURI}`);
  document.addEventListener("securitypolicyviolation", listen);
  try {
    for (const { view } of everyView()) {
      drawAt(view, stateAt(view.contents.steps[0]!.id), 1280);
    }
    drawAt(viewOf("sign-in", 0, "quiet", "marked"), stateAt("start"), 1280);
    await new Promise((resolve) => setTimeout(resolve, 100));
    same(seen, [], "policy violations");
  } finally {
    document.removeEventListener("securitypolicyviolation", listen);
    unstage();
  }
});

test("plain says what it can draw", () => {
  same(plain.id, "plain", "id");
  ok(plain.canRun(), "canRun");
  for (const c of parts.screens) {
    for (const r of rolesOf(c)) ok(plain.roles.includes(r), `plain does not draw ${r} of ${c.screen}`);
  }
  for (const list of Object.values(parts.versions)) {
    for (const m of list) ok(plain.frames.includes(m.arrangement.frame), `plain does not lay out ${m.arrangement.frame}`);
  }
  same([...plain.roles], ["brand", "title", "lead", "notices", "fields", "actions", "facts", "collection",
    "figures", "shares", "calendar", "links", "process", "groups"], "roles");
  same([...plain.frames], ["center", "split", "top", "full"], "frames");
});

// Mount with shared behavior for all form tests. Bare drawings only draw.
function drawForm(view: ReturnType<typeof viewOf>, state: ReturnType<typeof stateAt>, width: number) {
  const host = stage(width);
  const acts: Drawn["acts"] = [];
  const drawing = show(plain, host, view, {
    state: () => state,
    act: async (does, values = {}) => { acts.push({does, values}); },
    watch: () => () => {}, reset() {},
  });
  return { host, acts, drawing };
}

test("required email stays on the form, linked to its own error, until valid", () => {
  try {
    const {host,acts}=drawForm(viewOf("email-sign-in",0,"quiet","neutral"),stateAt("email"),390);
    const email=host.querySelector<HTMLInputElement>("#email")!;
    const send=primaries(host)[0]!;
    for (const value of ["","   ","person","person@@example.org","a".repeat(250)+"@example.org"]) {
      email.value=value;
      send.click();
      same(acts.length,0,"invalid submission reached the flow");
      same(email.getAttribute("aria-invalid"),"true","invalid mark");
      ok(document.activeElement===email,"focus the email field");
      const problem=host.querySelector('[role="alert"]');
      ok(problem?.textContent?.includes(value.trim() ? "valid email" : "required"),"explain the field error");
      ok(email.getAttribute("aria-describedby")?.split(" ").includes(problem!.id),"linked feedback");
    }
    host.querySelector<HTMLButtonElement>('[data-action="backemail"]')!.click();
    same(acts.length,1,"back stays available");
    email.value="user@example.org";
    email.dispatchEvent(new Event("input",{bubbles:true}));
    ok(!email.hasAttribute("aria-invalid")&&!host.querySelector('[role="alert"]'),"error cleared");
    email.dispatchEvent(new KeyboardEvent("keydown",{key:"Enter",bubbles:true,cancelable:true}));
    same(acts.at(-1),{does:"sendLink",values:{email:"user@example.org"}},"keyboard submit");
  } finally { unstage(); }
});

test("field constraints apply to every drawing and retain the hint and siblings", () => {
  try {
    const view=structuredClone(viewOf("add-passkey",0,"tidy","neutral"));
    const step=view.contents.steps[0]!;
    step.fields=[
      {id:"label",kind:"text",required:true,label:"Title",hint:"Use a short title."},
      {id:"other",kind:"email",required:false,label:"Contact"}
    ];
    const {host,acts}=drawForm(view,stateAt("start"),390);
    const title=host.querySelector<HTMLInputElement>("#label")!;
    const other=host.querySelector<HTMLInputElement>("#other")!;
    const hint=title.getAttribute("aria-describedby")!;
    title.value="  "; other.value="unfinished";
    primaries(host)[0]!.click();
    same(acts.length,0,"invalid values");
    same(host.querySelectorAll('[aria-invalid="true"]').length,2,"flag both");
    ok(title.getAttribute("aria-describedby")?.includes(hint),"hint retained");
    ok(document.activeElement===title,"first invalid");
    title.value="First";
    primaries(host)[0]!.click();
    same(acts.length,0,"nonempty optional email must be valid");
    ok(document.activeElement===other,"optional field focus");
    same(other.value,"unfinished","preserve local draft");
    same(title.getAttribute("aria-describedby"),hint,"original description");
    other.value="";
    primaries(host)[0]!.click();
    same(acts.length,1,"empty optional value is valid");
  } finally { unstage(); }
});

test("required choices need a selection and accept an explicit empty option", () => {
  try {
    for (const count of [2, 10]) {
      const view = structuredClone(viewOf("add-passkey", 0, "quiet", "neutral"));
      const options = Array.from({length:count}, (_,i)=>({id:i?String(i):"",label:i?String(i):"Use default"}));
      view.contents.steps[0]!.fields = [{id:"option", label:"Option", required:true, kind:"choice", options}];
      const {host,acts}=drawForm(view, {...stateAt("start"),values:{option:"missing"}}, 390);
      primaries(host)[0]!.click();
      same(acts.length,0,"missing choice");
      const select=host.querySelector("select");
      if (select) select.selectedIndex=0;
      else host.querySelector<HTMLInputElement>("input")!.checked=true;
      primaries(host)[0]!.click();
      same(acts.length,1,"explicit selection");
      unstage();
    }
  } finally { unstage(); }
});

test("named constraints on generated text fields give feedback before the action", () => {
  try {
    for (const [validation,bad,good] of [
      ["hostname","https://example.com","shop.example.com"],
      ["settingName","keyRef","brandColor"],
      ["publicValue","not allowed","blue"],
      ["storeId","not/an/id","test-store"]
    ] as const) {
      const view = structuredClone(viewOf("add-passkey", 0, "quiet", "neutral"));
      view.contents.steps[0]!.fields = [{id:"label",label:"Value",kind:"text",required:true,validation}];
      const {host,acts}=drawForm(view,stateAt("start"),390);
      const input=host.querySelector<HTMLInputElement>("input")!;
      input.value=bad;
      primaries(host)[0]!.click();
      same(acts.length,0,"invalid "+validation);
      ok(host.querySelector('[role="alert"]')?.textContent,"missing message for "+validation);
      input.value=good;
      primaries(host)[0]!.click();
      same(acts.length,1,"valid "+validation);
      unstage();
    }
  } finally { unstage(); }
});

test("the form can declare a submit button independent of visual weight", () => {
  try {
    const view = structuredClone(viewOf("email-sign-in", 0, "quiet", "neutral"));
    const step = view.contents.steps.find(s => s.id === "email")!;
    step.submit = "sendlink";
    for (const action of step.actions!) action.weight = action.id === "sendlink" ? "secondary" : "primary";
    const {host,acts}=drawForm(view,stateAt("email"),390);
    host.querySelector<HTMLButtonElement>('[data-action="sendlink"]')!.click();
    same(acts.length,0,"secondary submit validates");
    primaries(host)[0]!.click();
    same(acts[0]?.does,"backEmail","primary navigation bypasses validation");
    const email=host.querySelector<HTMLInputElement>("#email")!;
    email.value="user@example.org";
    email.dispatchEvent(new KeyboardEvent("keydown",{key:"Enter",bubbles:true,cancelable:true}));
    same(acts.at(-1)?.does,"sendLink","Enter follows submit semantics");
  } finally { unstage(); }
});

test("generated mobile repository entry validates all fields and accepts a blank default branch",()=>{
  try {
    const state=stateAt("repository");
    state.options={connection:[{id:"",label:"Public repository"},{id:"saved",label:"Existing connection"}]};
    state.values={connection:""};
    const {host,acts}=drawForm(viewOf("deployables/sites",0,"quiet","neutral"),state,320);
    const submit=primaries(host)[0]!;
    submit.click();
    same(host.querySelectorAll('[aria-invalid="true"]').length,2,"only package and URL required");
    const input=(key:string)=>host.querySelector<HTMLInputElement>("#"+key)!;
    input("package").value="invalid id";
    input("url").value="https://name@github.com/example/repo";
    input("branch").value="release/../main";
    submit.click();
    same(host.querySelectorAll('[aria-invalid="true"]').length,3,"inline feedback for every field");
    same(acts.length,0,"blocked unsafe values");
    input("package").value="app";
    input("url").value="https://github.com/example/repo";
    input("branch").value="";
    submit.click();
    same(acts,[{does:"prepare",values:{package:"app",url:"https://github.com/example/repo",branch:"",connection:""}}],"review only");
    ok(host.scrollWidth<=host.clientWidth+1,"fits small screens");
  } finally {unstage();}
});
