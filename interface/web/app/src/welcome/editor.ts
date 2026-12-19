import { action, el } from "./dom";
import type { Shots } from "./example";
import { count, numberOf, type Result } from "./rules";
import type { WelcomeDoc, Density, Pick } from "./types";

type Choice = { look: string; kit: string; density: Density };
type Question = { current: Choice; looks: string[]; kits: string[]; request: string };
export type Suggest = (input: Question, signal: AbortSignal) => Promise<unknown>;

// The host returns a selection from the offered catalogue, never UI or
// an operation. Recheck it here even when the provider already checked it.
function checked(q: Question, value: unknown): Choice | undefined {
  if (!value || typeof value !== "object" || Object.keys(value).sort().join() !== "density,kit,look") return;
  const {look, kit, density} = value as Partial<Choice>;
  if (!look || !q.looks.includes(look) || !kit || !q.kits.includes(kit)) return;
  if (density !== "normal" && density !== "roomy" && density !== "compact") return;
  const old = q.current;
  const changes = Number(old.look !== look) + Number(old.kit !== kit) + Number(old.density !== density);
  const preset = look === "classic" && kit === (q.kits.includes("graphite") ? "graphite" : old.kit) && density === "compact";
  if (!changes || (changes !== 1 && !preset)) return;
  return {look, kit, density};
}

// Work on a copy. Never send preview choices through the settings API.
export function editor(
  doc: WelcomeDoc,
  shots: Shots,
  original: Result,
  apply: (result: Result) => Promise<string | undefined>,
  back: string,
  done: () => void,
  suggest?: Suggest,
  validateRequest?: (value: string) => string,
) {
  const title = el("h1", "", "Edit look");
  const modal = el("dialog", "mw-editor");
  modal.setAttribute("aria-label", "Edit look");
  const controls = el("div", "mw-editor-fields");
  const picture = el("div", "mw-sample");
  const caption = el("p");
  const note = el("p");
  note.setAttribute("role", "status");
  const select = (name: string, label: string, rows: { id: string; label: string }[], value: string) => {
    const field = el("select");
    field.name = name;
    for (const row of rows) field.add(new Option(row.label, row.id));
    field.value = value;
    if (field.selectedIndex < 0) field.selectedIndex = 0;
    controls.append(el("label", "", label, field));
    return field;
  };
  const look = select(
    "look",
    "Style",
    doc.looks.map((l) => ({ id: l.id, label: l.name })),
    original.look,
  );
  const kit = select("kit", "Colors", doc.kits, original.kit);
  const density = select(
    "density",
    "Spacing",
    ["compact", "normal", "roomy"].map((id) => ({ id, label: id[0]!.toUpperCase() + id.slice(1) })),
    original.density,
  );
  const kind = select(
    "kind",
    "Preview screen",
    doc.kinds.map((k) => ({ id: k.id, label: k.name })),
    doc.kinds.find((k) => k.state.pieces)?.id ?? doc.kinds[0]!.id,
  );
  const layouts = doc.kinds.map((k) => select("way-" + k.id, "Layout", k.ways, original.ways[k.id]!));
  const button = (label: string, fn: () => void, primary = false) => {
    const b = action("custom", primary ? "primary" : "secondary", label);
    b.onclick = fn;
    return b;
  };
  const base = doc.kinds[0]!.id;
  let box: HTMLElement | undefined;
  let pending = false;
  let assisted = false;
  let cancelSuggestion: (() => void) | undefined;
  function invalidate() {
    cancelSuggestion?.();
    cancelSuggestion = undefined;
  }
  function drop() {
    invalidate();
    if (box) shots.drop(box);
    box = undefined;
    modal.close();
    modal.remove();
  }
  const cancel = button("Cancel", drop);
  const reset = button("Reset", () => {
    assisted = false;
    look.value = original.look;
    kit.value = original.kit;
    density.value = original.density;
    layouts.forEach((field, i) => {
      field.value = original.ways[doc.kinds[i]!.id]!;
    });
    preview();
  });
  function current() {
    const r: Result = {
      ...original,
      ...(assisted ? { assisted: true } : {}),
      look: look.value,
      kit: kit.value,
      density: density.value as Density,
      ways: { ...original.ways },
      picks: [...original.picks],
      taste: { ...original.taste, ways: { ...original.taste.ways } },
    };
    const record = (step: Pick["step"], was: string, chosen: string, kind = base) => {
      if (was !== chosen) r.picks.push({ step, kind, chosen, shown: [was, chosen] });
    };
    record("style", original.look, r.look);
    record("colour", original.kit, r.kit);
    record("room", original.density, r.density);
    layouts.forEach((field, i) => {
      const id = doc.kinds[i]!.id;
      if (field.value === original.ways[id]) return;
      record("layout", original.ways[id]!, field.value, id);
      r.taste.ways[id] = r.ways[id] = field.value;
    });
    r.picks = r.picks.slice(-22);
    r.number = numberOf(doc, r);
    return r;
  }
  const save = button(
    "Save changes",
    async () => {
      if (pending) return;
      const r = current();
      invalidate();
      pending = true;
      const fields = modal.querySelectorAll<HTMLButtonElement | HTMLSelectElement | HTMLInputElement>("button,select,input");
      fields.forEach((f) => {
        f.disabled = true;
      });
      note.textContent = "Saving…";
      let failure: string | undefined;
      try {
        failure = await apply(r);
      } catch {
        failure = "Could not save. Try again.";
      }
      if (!modal.isConnected) return;
      pending = false;
      if (failure) {
        note.textContent = failure;
        fields.forEach((f) => {
          f.disabled = false;
        });
        save.focus();
        return;
      }
      const finish = button(
        back,
        () => {
          drop();
          done();
        },
        true,
      );
      modal.replaceChildren(el("h1", "", "Look saved"), caption, finish);
      modal.oncancel = () => {
        drop();
        done();
      };
      finish.focus();
    },
    true,
  );
  function preview() {
    invalidate();
    const r = current();
    const index = kind.selectedIndex;
    layouts.forEach((field, i) => {
      field.parentElement!.hidden = i !== index;
    });
    if (box) shots.drop(box);
    box = shots.shot({ kind: kind.value, way: r.ways[kind.value]!, look: r.look, kit: r.kit, density: r.density });
    picture.replaceChildren(box);
    caption.textContent = "Combination " + r.number.toLocaleString("en-US") + " of " + count(doc).toLocaleString("en-US");
    note.textContent = "";
    save.disabled = r.number === original.number && original.picks.length === 0;
  }
  const expand = button("Enlarge preview", () => {
    const full = modal.toggleAttribute("data-enlarged");
    expand.textContent = full ? "Back to editing" : "Enlarge preview";
    if (full) picture.scrollIntoView({ block: "nearest" });
  });
  const preset = button("MemQL Classic", () => {
    assisted = false;
    look.value = "classic";
    if (doc.kits.some((k) => k.id === "graphite")) kit.value = "graphite";
    density.value = "compact";
    preview();
    if (!doc.kits.some((k) => k.id === "graphite")) note.textContent = "Using your account colors with the Classic style.";
  });
  if (suggest && validateRequest) {
    const more = button("Layout options", () => {
      const open = controls.toggleAttribute("data-expanded");
      more.setAttribute("aria-expanded", String(open));
      more.textContent = open ? "Hide options" : "Layout options";
    });
    more.className = "mw-layout-options";
    more.setAttribute("aria-expanded", "false");
    controls.insertBefore(more, kind.parentElement);
    for (const field of [kind, ...layouts]) field.parentElement!.classList.add("mw-layout-field");
  }
  function assist(suggest: Suggest, problem: (value: string) => string) {
    const input = el("input");
    input.placeholder = "Try “make the spacing roomy”";
    input.setAttribute("aria-label", "Describe a change to the look");
    input.autocomplete = "off";
    input.maxLength = 512;
    input.required = true;
    note.id = "mw-assist-status";
    const answer = el("div", "mw-tools");
    const ask = button("Suggest", async () => {
      invalidate();
      const request = input.value.trim();
      const error = problem(request);
      if (error) {
        input.setAttribute("aria-invalid", "true");
        input.setAttribute("aria-describedby", "mw-assist-hint mw-assist-status");
        note.textContent = error;
        input.focus();
        return;
      }
      const selection = () => ({
        current: {look: look.value, kit: kit.value, density: density.value as Density},
        looks: doc.looks.map(row => row.id),
        kits: doc.kits.map(row => row.id),
        request,
      });
      const snapshot = JSON.stringify(selection());
      const live = () => modal.isConnected && !pending && snapshot === JSON.stringify(selection());
      const work = new AbortController();
      const unavailable = () => {
        invalidate();
        note.textContent = "No suggestion available. You can still edit the look.";
      };
      const timer = setTimeout(unavailable, 30_000);
      cancelSuggestion = () => {
        clearTimeout(timer);
        work.abort();
        answer.replaceChildren();
        note.textContent = "";
      };
      note.textContent = "Preparing a suggestion…";
      let data: unknown;
      try {
        data = await suggest(selection(), work.signal);
      } catch {
        data = undefined;
      }
      clearTimeout(timer);
      if (work.signal.aborted) return;
      if (!live()) return invalidate();
      const choice = checked(selection(), data);
      if (!choice) return unavailable();
      const style = doc.looks.find(row => row.id === choice.look)!;
      const colors = doc.kits.find(row => row.id === choice.kit)!;
      note.textContent = "Suggested · " + [style.name, colors.label, choice.density].join(" / ");
      answer.append(button("Use suggestion", () => {
        if (!live() || work.signal.aborted) return invalidate();
        assisted = true;
        look.value = choice.look;
        kit.value = choice.kit;
        density.value = choice.density;
        preview();
        note.textContent = "Preview only. Save changes to keep it.";
        save.focus();
      }, true), button("Dismiss", () => {
        invalidate();
        input.focus();
      }));
    });
    input.oninput = () => {
      invalidate();
      if (input.hasAttribute("aria-invalid") && !problem(input.value)) {
        input.removeAttribute("aria-invalid");
        input.setAttribute("aria-describedby", "mw-assist-hint");
        note.textContent = "";
      }
    };
    input.onkeydown = (e) => {
      if (e.key === "Enter" && !e.isComposing) {
        e.preventDefault();
        ask.click();
      }
    };
    const hint = el("small", "", "Uses your paired Fleet machine. Leave out private details.");
    hint.id = "mw-assist-hint";
    input.setAttribute("aria-describedby", hint.id);
    return el("div", "mw-ask", input, ask, answer, hint);
  }
  controls.onchange = preview;
  modal.oncancel = (e) => {
    e.preventDefault();
    if (!pending) drop();
  };
  modal.append(
    el("div", "mw-tools", title, doc.looks.some((l) => l.id === "classic") && preset),
    el("div", "mw-custom", controls, el("div", "", picture, el("div", "mw-preview-tools", caption, expand))),
    ...(suggest && validateRequest ? [assist(suggest, validateRequest)] : []),
    note,
    el("div", "mw-tools", reset, cancel, save),
  );
  return {
    open(frame: HTMLElement) {
      frame.append(modal);
      modal.showModal();
      preview();
      look.focus();
    },
    drop,
  };
}
