// A small test harness for the browser: tests are registered by name and run
// in the order they are written, each within ten seconds.

export interface Result {
  name: string;
  ok: boolean;
  error?: string;
}

const LIMIT_MS = 10_000;

const tests: { name: string; run: () => void | Promise<void> }[] = [];

/** Registers a test. */
export function test(name: string, run: () => void | Promise<void>): void {
  tests.push({ name, run });
}

/** Fails the test with the message unless the value is truthy. */
export function ok(value: unknown, message: string): asserts value {
  if (!value) {
    throw new Error(message);
  }
}

/** Fails the test unless the two values are the same as JSON text. */
export function same(actual: unknown, expected: unknown, message: string): void {
  const a = JSON.stringify(actual);
  const e = JSON.stringify(expected);
  if (a !== e) {
    throw new Error(`${message}: got ${a}, want ${e}`);
  }
}

/** Runs every test in the order written and returns a result for each. */
export async function runAll(): Promise<Result[]> {
  const results: Result[] = [];
  for (const t of tests) {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const late = new Promise<never>((_, reject) => {
      timer = setTimeout(() => reject(new Error(`took longer than ${LIMIT_MS / 1000} seconds`)), LIMIT_MS);
    });
    try {
      await Promise.race([Promise.resolve().then(t.run), late]);
      results.push({ name: t.name, ok: true });
    } catch (e) {
      results.push({ name: t.name, ok: false, error: e instanceof Error ? e.message : String(e) });
    } finally {
      clearTimeout(timer);
    }
  }
  return results;
}
