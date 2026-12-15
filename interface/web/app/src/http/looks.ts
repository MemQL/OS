// The welcome's document (GET /_interface/welcome) at the address that
// serves the page, fetched once and kept for the reader's life, and the
// names of the instance's looks read from it: each look's id, name and
// label, in order. The document is public, and the looks are the instance's,
// the same for every account.
import type { LookName } from "../flow/look";
import { VIEW_TIMEOUT_MS } from "./views";

type Loose = Record<string, unknown>;

/**
 * A reader of the welcome's document, as JSON not yet checked: it is fetched
 * when first asked, with VIEW_TIMEOUT_MS to answer, and kept for as long as
 * the reader is kept; asks while the fetch runs share it. A fetch that fails
 * (no answer, a status other than 2xx, or no JSON) rejects, and is made again
 * by the next ask. get is the fetch it uses.
 */
export function welcomeDocument(base: string, get: typeof fetch = (input, init) => fetch(input, init)): () => Promise<unknown> {
  const read = async (): Promise<unknown> => {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), VIEW_TIMEOUT_MS);
    try {
      const response = await get(`${base}/_interface/welcome`, { signal: controller.signal });
      if (!response.ok) throw new Error(`the welcome's document: status ${response.status}`);
      return (await response.json()) as unknown;
    } finally {
      clearTimeout(timer);
    }
  };
  let kept: Promise<unknown> | undefined;
  return () => {
    if (!kept) {
      const reading = read();
      kept = reading;
      reading.catch(() => {
        if (kept === reading) kept = undefined;
      });
    }
    return kept;
  };
}

/**
 * A reader of the looks a document lists, each with an id, a name and a
 * label that are texts; undefined when the document cannot be read or lists
 * none. Asked again after a document that listed none, the document is read
 * again.
 */
export function lookNamesIn(document: () => Promise<unknown>): () => Promise<LookName[] | undefined> {
  let named: Promise<LookName[] | undefined> | undefined;
  return () => {
    if (!named) {
      const reading = document().then(namesIn, () => undefined);
      named = reading;
      void reading.then((names) => {
        if (!names && named === reading) named = undefined;
      });
    }
    return named;
  };
}

/**
 * A reader of the looks the welcome's document lists at base (lookNamesIn
 * over welcomeDocument): fetched when first asked and kept for as long as the
 * reader is kept; only a read that gave no names is made again by the next
 * ask. get is the fetch it uses.
 */
export function httpLookNames(base: string, get: typeof fetch = (input, init) => fetch(input, init)): () => Promise<LookName[] | undefined> {
  return lookNamesIn(welcomeDocument(base, get));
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

/** The ids of the kits a welcome's document lists, in order, or undefined when it lists none this page can read. */
export function kitsIn(doc: unknown): string[] | undefined {
  const kits = typeof doc === "object" && doc !== null ? (doc as Loose)["kits"] : undefined;
  if (!Array.isArray(kits)) return undefined;
  const ids = (kits as unknown[]).flatMap((k) => {
    const id = typeof k === "object" && k !== null ? (k as Loose)["id"] : undefined;
    return typeof id === "string" && id ? [id] : [];
  });
  return ids.length ? ids : undefined;
}
