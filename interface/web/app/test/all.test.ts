// The entry of the browser tests: every test file, by name, then the run,
// whose results go to the harness that serves this page.
import { runAll } from "./harness";
import "./view.test";

const results = await runAll();
await fetch("/result", {
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ results }),
});
