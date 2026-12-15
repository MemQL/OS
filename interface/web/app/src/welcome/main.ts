// The welcome's entry: a bundle of its own, /welcome.js and /welcome.css,
// which the page loads only on a first visit. It imports nothing but types
// from the rest of the page: the page hands it what it needs when it calls
// start.
import "./welcome.css";

/** Shows the welcome. Not built yet: it throws, and nothing calls it today, so the page never loads this bundle. */
export function start(): never {
  throw new Error("the welcome is not built yet");
}
