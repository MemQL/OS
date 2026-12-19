// A transient ticket belongs to one open editor. Keep every poll tied to
// that draft. Never include the person's saved picks, profile or taste.
import type { ApiPort } from "./ports";
import type { Suggest } from "./welcome/editor";

function pause(signal: AbortSignal, ms: number): Promise<void> {
  return new Promise((resolve) => {
    const finish = () => {
      clearTimeout(timer);
      signal.removeEventListener("abort", finish);
      resolve();
    };
    const timer = setTimeout(finish, ms);
    signal.addEventListener("abort", finish, { once: true });
    if (signal.aborted) finish();
  });
}

export function appearanceSuggestion(api: ApiPort, accountOf: () => Promise<string | undefined>, revision: string, live: () => boolean): Suggest {
  return async ({ current, request }, signal) => {
    const bytes = new TextEncoder().encode(request.trim());
    if (!bytes.length || bytes.length > 512 || signal.aborted || !live()) return;
    const accountId = await accountOf();
    if (!accountId || signal.aborted || !live()) return;
    const { look, kit, density } = current;
    const base = { accountId, look, kit, density, revision };
    // A bounded base64url token keeps arbitrary UTF-8 out of the query grammar.
    const instruction = btoa(String.fromCharCode(...bytes))
      .replaceAll("+", "-")
      .replaceAll("/", "_")
      .replace(/=+$/, "");
    const call = async (action: string, extra: Record<string, string>) => {
      const reply = await api.call("interfaceLookPreview", { ...base, action, ...extra });
      return reply.kind === "rows" && reply.rows.length === 1 ? reply.rows[0] : undefined;
    };
    const initial = await call("ask", { instruction });
    const ticket = initial?.["ticket"];
    if (initial?.["state"] !== "waiting" || typeof ticket !== "string" || !/^[1-9][0-9]{0,19}\.[a-f0-9]{64}$/.test(ticket)) return;

    let finished = false;
    const cancel = () => {
      if (finished) return;
      finished = true;
      void call("cancel", { ticket }).catch(() => {});
    };
    signal.addEventListener("abort", cancel, { once: true });
    try {
      for (let attempt = 0; attempt < 34 && live() && !signal.aborted; attempt++) {
        await pause(signal, Math.min(250 + attempt * 150, 1000));
        if (!live() || signal.aborted) return;
        const result = await call("poll", { ticket });
        if (!live() || signal.aborted || !result) return;
        if (result["state"] === "waiting") continue;
        finished = result["state"] === "suggested" || result["state"] === "unavailable";
        return result["state"] === "suggested" ? result["choice"] : undefined;
      }
    } finally {
      signal.removeEventListener("abort", cancel);
      cancel();
    }
  };
}
