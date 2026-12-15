// The names of the instance's looks, read from the welcome's document (GET
// /_interface/welcome) at the address that serves the page: each look's id,
// name and label, in order. The document is public, and the looks are the
// instance's, the same for every account; nothing else in it is kept.
import type { LookName } from "../flow/look";
import { VIEW_TIMEOUT_MS } from "./views";

type Loose = Record<string, unknown>;

/**
 * A reader of the looks the document lists, each with an id, a name and a
 * label that are texts; undefined when the read fails, runs out of its time,
 * or the document lists none. It fetches the document when first asked, and
 * keeps the names it read for as long as the reader is kept: asks while the
 * fetch runs share it, and only a read that gave no names is made again by
 * the next ask. get is the fetch it uses.
 */
export function httpLookNames(base: string, get: typeof fetch = (input, init) => fetch(input, init)): () => Promise<LookName[] | undefined> {
  const read = async (): Promise<LookName[] | undefined> => {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), VIEW_TIMEOUT_MS);
    try {
      const response = await get(`${base}/_interface/welcome`, { signal: controller.signal });
      if (!response.ok) return undefined;
      return namesIn(await response.json());
    } catch {
      return undefined;
    } finally {
      clearTimeout(timer);
    }
  };
  let kept: Promise<LookName[] | undefined> | undefined;
  return () => {
    if (!kept) {
      const reading = read();
      kept = reading;
      void reading.then((names) => {
        if (!names && kept === reading) kept = undefined;
      });
    }
    return kept;
  };
}

/** The looks of a welcome's document, or undefined when it lists none this page can read. */
export function namesIn(doc: unknown): LookName[] | undefined {
  const looks = typeof doc === "object" && doc !== null ? (doc as Loose)["looks"] : undefined;
  if (!Array.isArray(looks)) return undefined;
  const names: LookName[] = [];
  for (const l of looks as unknown[]) {
    const look = typeof l === "object" && l !== null ? (l as Loose) : {};
    const [id, name, label] = [look["id"], look["name"], look["label"]];
    if (typeof id === "string" && id && typeof name === "string" && typeof label === "string") names.push({ id, name, label });
  }
  return names.length ? names : undefined;
}
