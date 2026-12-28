// Says how each test ended, on a line of its own, for browser_test.go. A test that was
// skipped, or is only planned, has not passed, and neither has a file without one.
import { inspect } from 'node:util';
import path from 'node:path';

const left = ({ skip, todo }) => (skip !== undefined ? 'it was skipped' : todo !== undefined ? 'it is only planned' : '');

export default async function* (events) {
  const said = {}; // what each file wrote beside its tests: why it could not be read
  for await (const { type, data } of events) {
    const { name, file = '' } = data;
    if (type === 'test:stderr') said[file] = (said[file] ?? '') + data.message;
    if (type !== 'test:pass' && type !== 'test:fail') continue;
    const fails = type === 'test:fail' && inspect(data.details.error.cause ?? data.details.error);
    // Node tells of a file by its path only where no test of it was told.
    const whole = path.isAbsolute(name) || !file;
    const error = whole ? said[file] ?? (fails || 'no test is in it') : fails || left(data);
    yield `${JSON.stringify({ name: whole ? path.basename(name) : `${path.basename(file)}: ${name}`, ok: !error, error })}\n`;
  }
}
