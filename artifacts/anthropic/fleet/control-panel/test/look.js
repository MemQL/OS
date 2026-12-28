// Sets the stand-in up for a person who wants to try the page by hand: with
// answers that take their time, and a second tab in which to approve.
{
  const how = new URLSearchParams(location.search);
  door.latency = 160;
  door.live = true;
  door.fill(how.has('big'));
  if (how.has('today')) door.speaks = 'today';
  if (how.has('empty')) door.machines = [];
  if (!how.has('plain')) {
    // The page asks for the brand first, so there is time to read the marks.
    const wait = fetch('test/fixtures/example.json').then(r => r.json()).then(kit => { door.brand = kit; });
    const { use } = window.claude;
    window.claude = Object.freeze({ use: async name => { await wait; return use(name); } });
  }
  const tabs = new BroadcastChannel('approvals');
  tabs.onmessage = ({ data: { id, how } }) => door.decide(id, how);
  document.addEventListener('click', e => {
    const a = e.target.closest?.('a[href^="https://id.example.test/"]');
    if (!a) return;
    e.preventDefault();
    const id = new URL(a.href).searchParams.get('request'), { says, details } = door.approvals[id];
    open(`test/approve.html#${encodeURIComponent(JSON.stringify({ id, says, details }))}`, '_blank');
  }, true);
}
