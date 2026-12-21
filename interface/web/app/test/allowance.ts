// The browser allows a page about 200 history changes in 10 seconds: it
// counts each pushState, replaceState, go, back and forward from the first
// of a run of 200, and ignores more until 10 seconds after that first one.
// This counts the same way, from before any test runs, so that tests with
// many changes of their own can wait until they fit.

let first = 0,
  count = 0;
const changes = history as unknown as Record<string, (...args: unknown[]) => unknown>;
for (const name of ["pushState", "replaceState", "go", "back", "forward"]) {
  const change = changes[name]!;
  changes[name] = function (this: History, ...args: unknown[]) {
    const now = performance.now();
    if (++count > 200 && now - first > 10_000) {
      first = now;
      count = 1;
    }
    return change.apply(this, args);
  };
}

/**
 * Waits until the browser will allow the number of history changes in a row,
 * for at most nine seconds, within a test's ten.
 */
export async function allowance(changes: number): Promise<void> {
  const until = performance.now() + 9_000;
  while (count + changes > 200 && performance.now() - first <= 10_000 && performance.now() < until)
    await new Promise((resolve) => setTimeout(resolve, 50));
}
