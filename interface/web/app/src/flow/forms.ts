import type apps from "../builtin/apps.json";
import { repositoryURL } from "../repository";
import { searchText } from "../search";
import type { Field, Step } from "../view";

/** A form may name its submit action independently of the button's styling. */
export function submission(step: Step) {
  if (!step.fields?.length) return undefined;
  return step.actions?.find(a => step.submit ? a.id === step.submit : a.weight === "primary");
}

/** Check the address syntax locally without looking up the account. */
export function validEmail(value: string): boolean {
  if (!value || value.length > 254) return false;
  const [local, domain, extra] = value.split("@");
  if (!local || !domain || extra !== undefined || local.length > 64) return false;
  if (local.startsWith(".") || local.endsWith(".") || local.includes("..")) return false;
  return /^[a-z0-9.!#$%&'*+/=?^_`{|}~-]+$/i.test(local)
    && domain.split(".").every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(label));
}

/** These names are part of the screen contract. Never evaluate expressions from a view. */
export function textProblem(rule: Field["validation"], value: string): string {
  switch (rule) {
    case "passTime":
      return /^[1-9][0-9]{0,5}$/.test(value) && Number(value) <= 527040 ? "" : "Enter 1 to 527040 whole minutes.";
    case "versionLabel":
      return /^[A-Za-z0-9][A-Za-z0-9 ._()-]{0,59}$/.test(value) && !value.endsWith(" ") ? "" :
        "Start with a letter or digit. Use up to 60 letters, numbers, spaces, dots, underscores, parentheses or dashes. Remove trailing spaces.";
    case "evidenceRef":
      return /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(value) ? "" :
        "Start with a letter or digit. Use up to 64 letters, digits, dots, underscores or dashes.";
    case "document":
      if (!value || value.trim() !== value) return "Remove spaces and blank lines from the start and end.";
      if (/(?!\n)[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\uFFFD]/u.test(value))
        return "Use plain text and line breaks without tabs, control characters or replacement symbols.";
      return new TextEncoder().encode(value).length <= 4096 ? "" : "Shorten the text to 4,096 UTF-8 bytes or fewer.";
    case "packageId":
      return /^[A-Za-z0-9_-]{1,64}$/.test(value) ? "" : "Use up to 64 letters, numbers, dashes or underscores.";
    case "repoUrl":
      return repositoryURL(value) ? "" : "Use https://github.com/owner/repository without credentials, extra paths or .git.";
    case "repoRef":
      return /^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$/.test(value) && !/\.\.|\/[/\.]|[./]$|\.lock(?:\/|$)/i.test(value) ? "" :
        "Enter a branch or tag of up to 100 characters, or leave it blank for the default branch.";
    case "search":
      return searchText(value) ? "" : "Use up to 80 characters on one line without control characters.";
    case "eightDigits":
      return /^[0-9]{8}$/.test(value.replace(/[\s-]/g, "")) ? "" : "Enter all 8 digits of the code.";
    case "settingName":
      return /^[A-Za-z][A-Za-z0-9_]{0,63}$/.test(value) && !value.endsWith("Ref") ? "" :
        "Start with a letter and use up to 64 letters, numbers or underscores. Names ending in Ref are reserved.";
    case "publicValue":
      return /^[a-zA-Z0-9:/_.-]{1,128}$/.test(value) ? "" :
        "Use up to 128 letters, numbers, dots, dashes, underscores, colons or slashes.";
    case "hostname":
      return value.length <= 128 && /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/.test(value) ? "" :
        "Enter a lowercase hostname, such as shop.example.com, without a path.";
    case "storeId":
      return /^[a-zA-Z0-9_-]{1,128}$/.test(value) ? "" :
        "Use the store ID with up to 128 letters, numbers, dashes or underscores.";
    case undefined:
      return "";
  }
}

/** A selected option may intentionally represent the empty value. */
export function fieldProblem(field: Field, value: string | undefined): string {
  if (field.kind === "choice") return field.required && value === undefined ? "Choose an option." : "";
  const text = value?.trim() ?? "";
  if (!text && field.validation === "search" && value) return textProblem("search", value);
  if (!text) return field.required ? field.label + " is required." : "";
  if (field.kind === "email" && !validEmail(text)) return "Enter a valid email address, such as name@example.com.";
  if (field.kind === "code" && field.validation !== "eightDigits" && !/^[0-9]+$/.test(text)) return "Enter the code using digits only.";
  return textProblem(field.validation, value ?? "");
}

/** Validate the submitted fields of a step, in the order the person sees
 * them. A picker with its own change action is an independent control. */
export function formProblems(fields: readonly Field[], values: Record<string,string>,
  options: Record<string, readonly {id:string}[]> = {}, held: readonly string[] = []): Map<string,string> {
  const errors = new Map<string,string>();
  for (const field of fields) {
    if (field.does || held.includes(field.id)) continue;
    const value = Object.hasOwn(values,field.id) ? values[field.id] : undefined;
    const choices = field.options?.length ? field.options : options[field.id];
    const message = field.kind === "choice" && value !== undefined && !choices?.some(o => o.id === value)
      ? "Choose an available option." : fieldProblem(field, value);
    if (message) errors.set(field.id, message);
  }
  return errors;
}

/** Only fields declared for this action may cross the review boundary.
 * Validate exact values again when rendering the API request. */
export function actionValues(form: (typeof apps)[number]["forms"][number],
  values: Record<string, string | number>, wire = false): Record<string, string> | undefined {
  const result: Record<string, string> = {};
  for (const field of form.fields) {
    const value = values[wire ? field.argument : field.id];
    if (typeof value !== "string" || fieldProblem(field as Field, value)) return;
    result[field.argument] = value;
  }
  return result;
}

/** Passed to the separate welcome bundle by the page that hosts it. */
export function suggestionProblem(value: string): string {
  const required = fieldProblem({ id: "request", kind: "text", label: "A description", required: true }, value);
  return required || (new TextEncoder().encode(value.trim()).length > 512 ? "Describe a small change in a few words." : "");
}
