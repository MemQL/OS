import { action, el } from "./dom";
import type { Shots } from "./example";
import { count, numberOf, type Result } from "./rules";
import type { WelcomeDoc, Density, Pick } from "./types";

// Work on a copy. Never send preview choices through the settings API.
export function editor(
  doc: WelcomeDoc,
  shots: Shots,
  original: Result,
  apply: (result: Result) => Promise<string | undefined>,
  back: string,
  done: () => void,
) {
  const title = el("h1", "", "Edit look");
  const modal = el("dialog", "mw-editor");
  modal.setAttribute("aria-label", "Edit look");
  const controls = el("div", "mw-options");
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
  function drop() {
    if (box) shots.drop(box);
    box = undefined;
    modal.close();
    modal.remove();
  }
  const cancel = button("Cancel", drop);
  const reset = button("Reset", () => {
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
      pending = true;
      const fields = modal.querySelectorAll<HTMLButtonElement | HTMLSelectElement>("button,select");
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
    look.value = "classic";
    if (doc.kits.some((k) => k.id === "graphite")) kit.value = "graphite";
    density.value = "compact";
    preview();
    if (!doc.kits.some((k) => k.id === "graphite")) note.textContent = "Using your account colors with the Classic style.";
  });
  controls.onchange = preview;
  modal.oncancel = (e) => {
    e.preventDefault();
    if (!pending) drop();
  };
  modal.append(
    el("div", "mw-tools", title, doc.looks.some((l) => l.id === "classic") && preset),
    el("div", "mw-custom", controls, el("div", "", picture, el("div", "mw-preview-tools", caption, expand))),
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
