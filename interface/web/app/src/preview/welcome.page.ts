// The entry of the gallery's page for the welcome, at /welcome/: it shows the
// welcome in #app as the address asks (see welcome.ts), or says that it did
// not load.
import "../page.css";
import "./welcome.page.css";
import { show } from "./welcome";

const host = document.getElementById("app");
if (!host) throw new Error("the page has no #app");

show(host, window.location.search)
  .then((shown) => {
    if (!shown) host.textContent = "The welcome did not load within three seconds.";
  })
  .catch(reportError);
