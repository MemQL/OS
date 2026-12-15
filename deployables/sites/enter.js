(async () => {
  const state = document.getElementById("state");
  const fail = () => { state.textContent = "This link didn't work. Open the sandbox's address again."; };
  const ticket = new URLSearchParams(location.hash.slice(1)).get("ticket") ?? "";
  history.replaceState(null, "", location.pathname);
  if (!/^[0-9a-f]{64}$/.test(ticket)) return fail();
  try {
    const answer = await fetch("/_memql/sandbox/enter", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ticket }),
      credentials: "same-origin",
      referrerPolicy: "same-origin",
      cache: "no-store",
    });
    if (answer.status === 204) location.replace("/");
    else fail();
  } catch {
    fail();
  }
})();
