import { fieldProblem } from "../../flow/forms";
import type { Field } from "../../view";

type Control = HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement;

function feedback(box: HTMLElement, controls: Control[], id: string, message: string) {
  let error = box.querySelector<HTMLElement>(".mi-field-error");
  if (!message && !error) return;
  if (message) {
    if (!error) {
      error = document.createElement("p");
      error.className = "mi-field-error";
      error.id = id;
      error.setAttribute("role", "alert");
      box.append(error);
    }
    if (error.textContent !== message) error.textContent = message;
  } else error?.remove();
  for (const control of controls) {
    const ids = (control.getAttribute("aria-describedby") ?? "").split(" ").filter(key => key && key !== id);
    if (message) {
      control.setAttribute("aria-invalid", "true");
      ids.push(id);
    } else control.removeAttribute("aria-invalid");
    if (ids.length) control.setAttribute("aria-describedby", ids.join(" "));
    else control.removeAttribute("aria-describedby");
  }
}

/** The behavior layer supplies errors. Only this drawing's field controls
 * receive focus or feedback, never a nested piece or inert preview. */
export function showFieldProblems(fields: readonly Field[], controls: Control[], prefix: string, errors: ReadonlyMap<string,string>) {
  let first: Control | undefined;
  for (const field of fields) {
    const name = (field.kind === "choice" ? prefix : "") + field.id;
    const group = controls.filter(c => c.name === name);
    const control = group[0];
    const box = control?.closest<HTMLElement>(".mi-field, .mi-choice");
    if (!control || !box) continue;
    const id = prefix + field.id + "-error";
    const message = errors.get(field.id) ?? "";
    if (message) {
      first ??= control;
      box.oninput = box.onchange = () => {
        const selected = group.find(c => c instanceof HTMLSelectElement ? c.selectedIndex >= 0 : !(c instanceof HTMLInputElement) || c.type !== "radio" || c.checked);
        const current = fieldProblem(field, selected?.value);
        feedback(box, group, id, current);
        if (!current) box.oninput = box.onchange = null;
      };
    } else box.oninput = box.onchange = null;
    feedback(box, group, id, message);
  }
  first?.focus();
}
