import type { generatedRuntime } from "./load-generated";
import type { FlowState } from "../state";

export interface Registration {
  args: { packageId: string; repoUrl: string; repoRef?: string; connection?: string };
  label: string;
  revision: string;
}

export function connections(rows: unknown, publicLabel: string) {
  if (!Array.isArray(rows) || rows.length > 50) return;
  const options = [{ id: "", label: publicLabel }];
  for (const row of rows) {
    const { id, label } = row ?? {};
    if (typeof id !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(id) ||
        typeof label !== "string" || !/^[A-Za-z0-9 ()._-]{1,48}$/.test(label) || !label.trim() ||
        options.some(o => o.id === id || o.label === label)) return;
    options.push({ id, label });
  }
  return options;
}

// Never carry an unchecked field from the drawing into the request.
export function proposal(state: FlowState, values: Record<string, string>,
  check: typeof generatedRuntime.textProblem): Registration | undefined {
  const { package: packageId = "", url: repoUrl = "", branch = "", connection = "" } = values;
  const selected = state.options?.connection?.find(o => o.id === connection);
  if (!selected || check("packageId", packageId) || check("repoUrl", repoUrl) ||
      (branch.trim() && check("repoRef", branch))) return;
  const args: Registration["args"] = { packageId, repoUrl };
  if (branch.trim()) args.repoRef = branch;
  if (connection) args.connection = connection;
  return { args, label: selected.label, revision: "" };
}
