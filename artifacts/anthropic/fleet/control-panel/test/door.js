// A stand-in for what the page meets in the assistant: `claude.use("mcp")` as the
// artifact runtime's contract 0.2.111 describes it, with an instance behind it. Its
// answers have the form of assistantdoor/{answer,read,act,describe,brand}.go. It
// refuses what the apps refuse, in fleet/{lending,removal,models}.go and in
// people/{changes,directory,invite}.go, and what is refused before one is asked, in
// assistantdoor/{act,approval,describe,limits,offer}.go.
//
// door.speaks = 'today' is an instance of an earlier release: fleetMachines.list
// with six fields, pause and resume, no People app. 'contract' is one that has it all.
//
// For tests and for looking only: it is put into the page before the page's own
// scripts, and whoever steers it does so through `window.door`.
(() => {
  const SERVER = 'MemQL - Example LLC';
  const copy = v => (v === undefined ? undefined : JSON.parse(JSON.stringify(v)));
  const order = v => (v && typeof v === 'object' && !Array.isArray(v) ? Object.fromEntries(Object.keys(v).sort().map(k => [k, order(v[k])])) : v);
  const same = (a, b) => JSON.stringify(order(a ?? {})) === JSON.stringify(order(b ?? {}));

  const WORDS = {
    not_offered: 'This is not open to assistants.',
    not_allowed: 'Your role or this record does not allow this.',
    invalid_input: 'Some of what was sent is missing or wrong.',
    stale_offer: 'This changed since it was last described.',
    needs_confirmation: 'This needs you, signed in.',
    try_again: 'This cannot be done just now. Try again shortly.',
    waiting: 'This waits for you to approve it with your passkey. Ask again to see whether you have.',
    declined: 'You declined this, and nothing was changed.',
    approval_ended: 'This approval cannot be used, or not any longer. It may have been used already, or what would happen has changed: read again before you ask for the change again.',
  };
  const CHANGED = 'What would happen has changed since you were asked, and nothing was done. Read again before you ask for the change again.';

  const door = {
    speaks: 'contract',
    viewer: 'u1',
    lacks: [],              // the apps that the viewer does not have
    calls: [],
    noMcp: false,
    assistant: null,        // while set, the assistant turns every call down with it
    authStatus: 'connected',
    instead: {},            // by task, tool or tool and app: the next answers, one each
    holding: false,         // while true, an action waits for door.release()
    latency: 0,
    shift: 0,               // how far the door's clock is ahead, in ms
    holdFor: 20000,         // how long an approval is waited for in one call
    waitFor: 25000,         // how long fleetChanges.wait is held
    brand: { name: 'memql-example' },
    revision: '0a1b2c3d4e5f',
    readAgainSeconds: 30,
    cut: false,
    pageSize: 0,
    pages: { 'peopleList.list': 200 }, // by task: how many rows one answer has
    most: { atOnce: 10, aMinute: 30, held: 3 }, // of run_action, for one person
    leaves: true,           // whether somebody may take themselves out of a group
    delivery: 'page',       // where the link of an invitation goes: email, page, failed or null
    asks: true,             // whether anybody can be asked for a touch here at all
    accepts: true,          // whether there is a page on which somebody accepts an invitation
    byLink: ['member', 'viewer'], // the roles that an invitation can give, or null when nobody says which
    work: [],
    watches: [],
    lists: 0,
    approvals: {},
    // What there is.
    people: [], groups: [], invitations: [], machines: [],
    roles: [
      { id: 'developer', name: 'developer', says: 'Builds the company’s apps, and manages everybody but its owner and its other developers.' },
      { id: 'admin', name: 'admin', says: 'Runs the company’s apps, and manages its members and viewers.' },
      { id: 'member', name: 'member', says: 'Works in the apps that are open to them, and manages nobody.' },
      { id: 'viewer', name: 'viewer', says: 'Looks at the apps that are open to them, and manages nobody.' },
    ],
    chosen: { small: [], medium: [], large: [] },
    exists: { inference: true, workbench: false, commands: false, computer_use: false, apps: false },
    expect: null,
    command: 'curl -fsSL https://os.example.test/fleet/cockpit | sh',
    why: null,              // why there is no command
    needs: ['Apple Silicon', 'macOS 13 or later', '16 GB of memory', 'Ollama'],
    notes: { inference: 'No app uses shared machines yet.' }, // by capability: what its slot says of it
    withheld: [],           // roles that nobody can be given just now
    version: 1,
  };
  window.door = door;
  const now = () => Date.now() + door.shift;
  const stamp = ms => new Date(ms).toISOString().replace(/\.\d+Z/, 'Z');

  // ── What the instance knows ──

  const RANK = { owner: 0, developer: 1, admin: 2, member: 3, viewer: 4 };
  const person = id => door.people.find(p => p.id === id);
  const group = id => door.groups.find(g => g.id === id);
  const me = () => person(door.viewer) ?? { id: door.viewer, name: 'Test Person', role: 'owner' };
  const members = g => (g.kind === 'company' ? door.people.map(p => p.id) : g.people);
  const below = p => p.id !== me().id && RANK[p.role] > RANK[me().role];
  const nameOf = s => (s.kind === 'everyone' ? 'Everyone' : (s.kind === 'person' ? person(s.id) : group(s.id))?.name ?? null);
  const owns = m => (m.owner ?? door.viewer) === door.viewer;
  const manages = () => me().role === 'owner';
  const lends = () => ['owner', 'developer'].includes(me().role);
  const leads = () => RANK[me().role] < 3;
  const custom = () => door.groups.filter(g => g.kind === 'custom');
  const gives = () => (leads() ? Object.keys(RANK).filter(r => (me().role === 'owner' ? r !== 'owner' : RANK[r] > RANK[me().role])) : []);
  const invitable = () => gives().filter(r => door.byLink.includes(r) && !door.withheld.includes(r));
  const mayBe = p => door.roles.map(r => r.id).filter(r => gives().includes(r) && r !== p?.role && !door.withheld.includes(r));
  const managed = p => leads() && !!p && below(p);
  // Whether somebody can be put into or taken out of a group by the viewer.
  const fits = { add: p => managed(p), takeOut: p => managed(p) || (door.leaves && leads() && p?.id === me().id) };
  const mayPerson = p => [managed(p) && mayBe(p).length && 'setRole', fits.add(p) && custom().some(g => !g.people.includes(p.id)) && 'add', fits.takeOut(p) && custom().some(g => g.people.includes(p.id)) && 'takeOut'].filter(Boolean);
  // denies: what a group holds back, by name; null: the Engine has not said it.
  const mayGroup = g => (g.kind !== 'custom' ? [] : g.denies === null ? [leads() && 'rename'].filter(Boolean) : [leads() && door.people.some(p => fits.add(p) && !g.people.includes(p.id)) && 'add', !g.denies && door.people.some(p => fits.takeOut(p) && g.people.includes(p.id)) && 'takeOut', leads() && 'rename', leads() && 'archive'].filter(Boolean));
  const mayUse = (m, c) => (m.shares?.[c] ?? []).some(s => s.kind === 'everyone' || (s.kind === 'person' && s.id === door.viewer) || (s.kind === 'group' && group(s.id) && members(group(s.id)).includes(door.viewer)));
  const sees = m => owns(m) || manages() || ['inference', 'workbench'].some(c => mayUse(m, c));
  const tested = m => (m.models ?? []).map(name => ({ name, sizes: Object.keys(door.chosen).filter(s => door.chosen[s].includes(name)) }));
  const state = m => (m.paused ? 'paused' : !m.online ? 'offline' : m.working ? 'working' : m.available ?? tested(m).some(x => x.sizes.length) ? 'ready' : 'needs_model');
  const CAPS = [['inference', 'Inference'], ['workbench', 'Workbench'], ['commands', 'Commands'], ['computer_use', 'Computer use'], ['apps', 'Apps']];
  door.touched = () => { door.version++; door.listeners.splice(0).forEach(go => go()); };
  door.listeners = [];

  const input = (name, more) => ({ name, type: 'string', required: true, ...more });
  const PAUSE = 'Stop assigning work to this machine. The job it is working on is taken back and waits for a machine. It fails when none takes it in time, or at once if this was its last try.';
  const RESUME = 'Allow this machine to receive work again. It can take five minutes until the machine asks for work.';
  const quoted = name => `"${name}"`;
  const bytes = text => new TextEncoder().encode(text).length;
  // The rules for the name of a machine and for that of a group.
  const machineName = n => !!n.trim() && bytes(n) <= 120 && !/\p{Cc}/u.test(n);
  const groupName = (n, g) => !!n.trim() && n.length <= 100 && !/[\p{Cc}\p{Cf}]/u.test(n) && !door.groups.some(o => o !== g && o.name.toLowerCase() === n.toLowerCase());
  const mail = p => `${quoted(p.name)} (${p.email})`;
  const an = role => `${/^[ao]/.test(role) ? 'an' : 'a'} ${role}`;
  const body = m => `It has ${[m.chip, m.memory && `${m.memory} GiB`].filter(Boolean).join(' and ') || 'nothing that tells it from another'}.`;
  const heads = g => (members(g).length === 1 ? '1 person' : `${members(g).length} people`);
  const offered = size => [...new Set(door.machines.filter(m => !m.removed).flatMap(m => m.models ?? []))].filter(m => !door.chosen[size].includes(m));
  const machineOf = id => door.machines.find(m => m.id === id && sees(m) && !m.removed);
  const whoIs = i => (i.kind === 'person' ? person(i.who) : i.kind === 'group' ? group(i.who) : i.kind === 'everyone' ? { name: 'everyone' } : null);
  const capName = id => CAPS.find(c => c[0] === id)[1].toLowerCase();

  // Each action: its app, the record it is for, whether the viewer has it for
  // that record, whether it needs a touch and with which words, and what it
  // does. no: the code with which the app refuses, by what is there now.
  // A viewer of the company changes nothing, not on a machine of their own either.
  const keeps = m => owns(m) && me().role !== 'viewer';
  const lending = m => owns(m) && lends();
  const allowed = role => `${role[0].toUpperCase()}${role.slice(1)}: ${door.roles.find(r => r.id === role).says.replace(/^./, c => c.toLowerCase())}`;
  const JOIN = 'They get what is shared with the group, now and later.';
  // Why nobody is invited, in the app's own words. An address that signs, spaces
  // or a name go with is none.
  const uninvited = ({ email, group: into }) => (into && (group(into)?.kind !== 'custom' || !leads()) ? 'not_allowed'
    : email.length > 100 ? ['invalid_input', 'An address can have at most 100 characters here, so that the approval shows all of it.']
    : !/^[^\s"'`()<>,:;@]+@[^\s"'`()<>,:;@]+[^\s"'`()<>,:;@.]$/.test(email) ? ['invalid_input', 'Only a plain email address can be invited, such as ana@example.com.']
    : door.people.some(p => p.email.toLowerCase() === email.toLowerCase()) ? ['invalid_input', 'Somebody in this company has this address already.']
    : door.invitations.some(i => i.email.toLowerCase() === email.toLowerCase()) && ['invalid_input', 'This address has an open invitation already, which has to be called off or to end before there is another one.']);
  const ACTIONS = {
    'fleetPause.pause': { today: true, app: 'fleet', type: 'machine', says: PAUSE, changes: ['fleetMachines.list'], open: m => keeps(m) && !m.paused && !m.revoked, run: m => { Object.assign(m, { paused: true, online: false, seen: null }); } },
    'fleetPause.resume': { today: true, app: 'fleet', type: 'machine', says: RESUME, changes: ['fleetMachines.list'], open: m => keeps(m) && m.paused && !m.revoked, run: m => { m.paused = false; } },
    'fleetRename.rename': { app: 'fleet', type: 'machine', says: 'Give your machine another name.', inputs: [input('name')], changes: ['fleetMachines.list'], open: keeps, no: (_, i) => !machineName(i.name) && 'invalid_input', run: (m, i) => { m.name = i.name; } },
    'fleetLend.share': {
      app: 'fleet', type: 'machine', says: 'Let a person or a group use one capability of your machine.', changes: ['fleetMachines.list'],
      inputs: () => [input('capability', { choices: ['inference', 'workbench'] }), input('kind', { choices: ['person', 'group'] }), input('who')],
      open: lending, no: (m, i) => (!door.exists[i.capability] ? 'invalid_input' : i.kind === 'person' && i.who === door.viewer ? 'not_allowed' : !whoIs(i) ? 'invalid_input' : (m.shares?.[i.capability] ?? []).length >= 200 && 'not_allowed'),
      touch: (m, i) => ({ says: `Let ${i.kind === 'group' ? 'the group ' : ''}${quoted(whoIs(i).name)} use ${capName(i.capability)} on ${quoted(m.name)}.`, details: [body(m), i.kind === 'group' ? `The group has ${heads(whoIs(i))} now, and whoever joins it later can use it too.` : `This is ${quoted(whoIs(i).email)}.`, 'Their requests run on this machine. You can take this back at any time.'] }),
      run: (m, i) => { const at = ((m.shares ??= {})[i.capability] ??= []); if (!at.some(s => s.kind === i.kind && s.id === i.who)) at.push({ kind: i.kind, id: i.who }); },
    },
    'fleetUnlend.unshare': {
      app: 'fleet', type: 'machine', says: 'Stop sharing one capability of your machine with a person or a group.', changes: ['fleetMachines.list'],
      inputs: [input('capability', { choices: ['inference', 'workbench'] }), input('kind', { choices: ['person', 'group', 'everyone'] }), input('who', { required: false })],
      open: m => keeps(m) && Object.values(m.shares ?? {}).some(s => s.length), no: (_, i) => (!door.exists[i.capability] || (i.kind !== 'everyone' && !i.who)) && 'invalid_input',
      run: (m, i) => { m.shares[i.capability] = (m.shares[i.capability] ?? []).filter(s => !(s.kind === i.kind && (s.kind === 'everyone' || s.id === i.who))); },
    },
    'fleetRemove.remove': { app: 'fleet', type: 'machine', says: 'End this machine’s access for good.', changes: ['fleetMachines.list'], open: m => keeps(m) || manages(), touch: m => ({
      says: owns(m) ? `Remove your machine ${quoted(m.name)} from the fleet.` : `Remove ${quoted(m.name)} from the fleet. It belongs to ${quoted(person(m.owner)?.name ?? 'somebody who is gone')}.`,
      details: [body(m), 'It gets no more work, and a job it is working on is taken back.', `Nothing is deleted on the machine itself. To use it again, ${owns(m) ? 'you have' : 'its owner has'} to add it again, as a new machine.`] }), run: m => { m.removed = true; } },
    'fleetModelUse.use': { app: 'fleet', says: 'Use a model for one size of work, on every machine of the company.', inputs: [input('size', { choices: ['small', 'medium', 'large'] }), input('model')], changes: ['fleetMachines.list', 'fleetModels.list'], open: manages, no: (_, i) => !door.chosen[i.size].includes(i.model) && !offered(i.size).includes(i.model) && 'invalid_input', run: (_, i) => {
      // A model does one size of work: choosing it for another moves it.
      for (const size of Object.keys(door.chosen)) if (size !== i.size) door.chosen[size] = door.chosen[size].filter(m => m !== i.model);
      if (!door.chosen[i.size].includes(i.model)) door.chosen[i.size].push(i.model);
    } },
    'fleetModelUse.stop': { app: 'fleet', says: 'Stop using a model for one size of work.', inputs: [input('size', { choices: ['small', 'medium', 'large'] }), input('model')], changes: ['fleetMachines.list', 'fleetModels.list'], open: manages, run: (_, i) => { door.chosen[i.size] = door.chosen[i.size].filter(m => m !== i.model); } },
    'fleetExpect.add': { app: 'fleet', says: 'Expect one machine from you for 30 minutes.', inputs: [input('name', { required: false })], changes: ['fleetExpected.status'], open: () => me().role !== 'viewer', no: (_, i) => i.name && !machineName(i.name) && 'invalid_input', run: (_, i) => { const open = door.expect?.until > now(); door.expect = { until: open ? door.expect.until : now() + 1800e3, name: i.name ?? '' }; } },
    'peopleInvite.invite': {
      app: 'people', says: 'Invite somebody. The link for them is shown to the person where they approve.', inputs: () => [input('email'), input('role', door.byLink && { choices: invitable() }), input('group', { required: false })], changes: ['peopleInvitations.list'],
      open: () => leads() && door.accepts && (!door.byLink || invitable().length > 0), no: (_, i) => uninvited(i),
      touch: (_, i) => ({ says: `Invite ${quoted(i.email)} as ${an(i.role)} of "Example LLC"${i.group ? `, and into the group ${quoted(group(i.group).name)}` : ''}.`, details: [allowed(i.role), i.group ? JOIN : 'They join no group.'] }),
      run: (_, i) => { door.invitations.push({ id: `i${++door.version}n`, email: i.email, role: i.role, groups: i.group ? [i.group] : [], expires: stamp(now() + 7 * 864e5), delivery: door.delivery }); },
    },
    'peopleCallOff.callOff': { app: 'people', type: 'invitation', says: 'Call off an invitation.', changes: ['peopleInvitations.list'], open: i => leads() && (i.may ?? ['callOff']).includes('callOff'), run: i => { door.invitations = door.invitations.filter(x => x !== i); } },
    'peopleSetRole.setRole': {
      app: 'people', type: 'person', says: 'Give somebody another role.', inputs: p => [input('role', { choices: mayBe(p) })], changes: ['peopleList.list'], open: p => mayPerson(p).includes('setRole'),
      no: (p, i) => (!managed(p) || !gives().includes(i.role) ? 'not_allowed' : p.role === i.role && 'invalid_input'),
      touch: (p, i) => ({ says: `Make ${mail(p)} ${an(i.role)} of "Example LLC".`, details: [`They are ${an(p.role)} now.`, allowed(i.role)] }), run: (p, i) => { p.role = i.role; },
    },
    'peopleGroupAdd.add': {
      app: 'people', type: 'group', says: 'Put somebody into a group.', inputs: [input('person')], changes: ['peopleGroups.list', 'peopleList.list'], open: g => mayGroup(g).includes('add'),
      no: (g, i) => (!fits.add(person(i.person)) ? 'not_allowed' : g.people.includes(i.person) && 'invalid_input'),
      touch: (g, i) => ({ says: `Put ${mail(person(i.person))} into the group ${quoted(g.name)} of "Example LLC".`, details: [JOIN, ...(g.opens ? [`Apps that the group opens: ${g.opens.join(', ')}.`] : [])] }), run: (g, i) => { g.people.push(i.person); },
    },
    'peopleGroupRemove.takeOut': {
      app: 'people', type: 'group', says: 'Take somebody out of a group.', inputs: [input('person')], changes: ['peopleGroups.list', 'peopleList.list'],
      // It is offered for a group that holds something back too, and only then refused,
      // so that whoever asks hears why.
      open: g => leads() && g.kind === 'custom' && (!!g.denies || mayGroup(g).includes('takeOut')),
      no: (g, i) => (!fits.takeOut(person(i.person)) ? 'not_allowed' : !g.people.includes(i.person) ? 'invalid_input' : g.denies && ['not_allowed', 'This group holds something back from whoever is in it, and leaving it could give them that, so nobody can be taken out of it here.']),
      run: (g, i) => { g.people = g.people.filter(p => p !== i.person); },
    },
    'peopleGroupCreate.create': { app: 'people', says: 'Create a group.', inputs: [input('name')], changes: ['peopleGroups.list'], open: leads, no: (_, i) => !groupName(i.name) && 'invalid_input', run: (_, i) => { door.groups.push({ id: `g${door.groups.length + 1}`, name: i.name, kind: 'custom', people: [] }); } },
    'peopleGroupRename.rename': { app: 'people', type: 'group', says: 'Rename a group.', inputs: [input('name')], changes: ['peopleGroups.list'], open: g => mayGroup(g).includes('rename'), no: (g, i) => (!groupName(i.name, g) || i.name === g.name) && 'invalid_input',
      touch: (g, i) => ({ says: `Rename the group ${quoted(g.name)} of "Example LLC" to ${quoted(i.name)}.`, details: [`${heads(g)[0].toUpperCase()}${heads(g).slice(1)} now.`] }), run: (g, i) => { g.name = i.name; } },
    'peopleGroupArchive.archive': { app: 'people', type: 'group', says: 'Archive a group.', changes: ['peopleGroups.list', 'peopleList.list'], open: g => mayGroup(g).includes('archive'), touch: g => ({ says: `Archive the group ${quoted(g.name)} of "Example LLC". It cannot be brought back here.`, details: ['Everybody in it loses what is shared with the group. They stay in the company.', `In it now: ${g.people.map(p => quoted(person(p)?.name ?? 'somebody')).join(', ') || 'nobody'}.`] }), run: g => { door.groups = door.groups.filter(x => x !== g); } },
  };
  door.actions = ACTIONS;
  const recordOf = (type, id) => ({ machine: machineOf, person, group, invitation: id => door.invitations.find(i => i.id === id) }[type]?.(id));

  const READS = {
    'fleetMachines.list': { today: true, app: 'fleet', rows: () => door.machines.filter(m => !m.removed && sees(m) && !(door.speaks !== 'today' && m.revoked)).map(m => {
      const now = state(m), quiet = !!(m.paused || m.revoked);
      const base = { name: m.name, online: !!m.online && !quiet, available: !quiet && ['ready', 'working'].includes(now), paused: !!m.paused, seen: m.seen ?? null };
      if (door.speaks === 'today') return { id: m.id, fields: { ...base, revoked: !!m.revoked } };
      const near = owns(m) || manages();
      return { id: m.id, fields: {
        ...base, state: now, mine: owns(m), owner: person(m.owner ?? door.viewer)?.name ?? me().name,
        chip: near ? m.chip ?? null : null, memory: near ? m.memory ?? null : null, system: near ? m.system ?? null : null, version: near ? m.version ?? '1.0.0' : null,
        models: near ? tested(m) : null,
        capabilities: CAPS.filter(([id]) => near || mayUse(m, id)).map(([id, name]) => ({
          id, name, exists: door.exists[id], shareable: ['inference', 'workbench'].includes(id), note: door.notes[id] ?? null,
          shares: near ? (m.shares?.[id] ?? []).map(s => ({ ...s, name: nameOf(s) })) : null,
        })),
      } };
    }) },
    'fleetRecipients.list': { app: 'fleet', open: lends, rows: () => [
      ...door.groups.map(g => ({ id: `group.${g.id}`, fields: { kind: 'group', name: g.name, detail: heads(g) } })),
      ...door.people.filter(p => p.id !== door.viewer).map(p => ({ id: `person.${p.id}`, fields: { kind: 'person', name: p.name, detail: p.email } }))] },
    'fleetModels.list': { app: 'fleet', open: manages, rows: () => Object.keys(door.chosen).map(size => ({ id: size, fields: { size, models: door.chosen[size], offered: offered(size) } })) },
    'fleetChanges.wait': { app: 'fleet', inputs: [input('after', { required: false })], hold: async (given, gone) => {
      if (given.after === `v${door.version}`) await Promise.race([new Promise(go => door.listeners.push(go)), new Promise(go => setTimeout(go, door.waitFor)), gone]);
      return [{ id: 'fleet', fields: { mark: `v${door.version}` } }];
    } },
    'fleetExpected.status': { app: 'fleet', rows: () => { const open = !!door.expect && door.expect.until > now(); return [{ id: 'expected', fields: { open, until: open ? stamp(door.expect.until) : null, name: open && door.expect.name || null, command: door.command, why: door.command ? null : door.why, needs: door.needs } }]; } },
    'peopleList.list': { app: 'people', rows: () => (leads() ? door.people : []).map(p => ({ id: p.id, fields: { name: p.name, email: p.email, role: p.role, me: p.id === door.viewer, may: mayPerson(p) } })) },
    'peopleGroups.list': { app: 'people', rows: () => (leads() ? door.groups : []).map(g => ({ id: g.id, fields: { name: g.name, kind: g.kind, people: members(g).filter(person), holdsBack: g.denies === undefined ? '' : g.denies, may: g.may ?? mayGroup(g) } })) },
    'peopleInvitations.list': { app: 'people', open: leads, rows: () => door.invitations.map(({ id, ...fields }) => ({ id, fields: { may: ['callOff'], delivery: null, ...fields } })) },
    'peopleRoles.list': { app: 'people', rows: () => door.roles.filter(r => gives().includes(r.id)).map(({ id, ...fields }) => ({ id, fields })) },
  };
  const spoken = t => t && (door.speaks === 'contract' || t.today);

  // ── The door's tools ──

  const refused = (code, more) => ({ refused: { code, message: WORDS[code], ...more } });
  const answers = {
    get_brand: () => ({ value: copy(door.brand) }),
    async read_data(given, gone) {
      const read = READS[given.task];
      if (door.lacks.includes(given.app)) return refused('not_allowed');
      if (!spoken(read) || read.app !== given.app) return refused('not_offered');
      if (read.open && !read.open()) return refused('not_allowed');
      const all = read.hold ? await read.hold(given.inputs ?? {}, gone) : read.rows();
      const from = given.after ? Number(given.after.slice(1)) : 0, size = (given.task === 'fleetMachines.list' && door.pageSize) || door.pages[given.task] || all.length;
      const value = { rows: all.slice(from, from + size), readAt: stamp(now()), readAgainSeconds: door.readAgainSeconds };
      if (from + size < all.length) value.next = `c${from + size}`;
      if (door.cut) value.cut = true;
      return { value };
    },
    describe_app(given) {
      if (!['fleet', 'people'].includes(given.app)) return refused('not_offered');
      if (given.app === 'people' && door.speaks === 'today') return refused('not_offered');
      if (door.lacks.includes(given.app)) return refused('not_allowed');
      const type = given.recordType ?? (given.app === 'fleet' ? 'machine' : 'person');
      const record = given.record && recordOf(type, given.record);
      const entry = (task, a, full) => ({ task, says: a.says, needsRecord: !!a.type, ...(a.type && { recordType: a.type }), inputs: full ? copy(typeof a.inputs === 'function' ? a.inputs(record) : a.inputs ?? []) : [], changes: a.changes, ...(a.touch && { touch: true }), ...(full && { revision: door.revision }) });
      const mine = Object.entries(ACTIONS).filter(([, a]) => spoken(a) && a.app === given.app);
      const all = mine.filter(([, a]) => (given.record && a.type ? a.type === type && record && a.open(record) : a.type || a.open()));
      const here = ([, a]) => door.asks || !a.touch;
      const actions = all.filter(here).map(([task, a]) => entry(task, a, given.record || !a.type));
      const notOffered = all.filter(x => !here(x)).map(([task, a]) => ({ title: `${task.split('.')[1].replace(/^./, c => c.toUpperCase())} ${a.type ?? 'invitation'}`, why: 'not possible here just now' }));
      const reads = Object.entries(READS).filter(([, r]) => spoken(r) && r.app === given.app && (!r.open || r.open()))
        .map(([task]) => ({ task, says: 'Reads.', shape: 'many', inputs: copy(READS[task].inputs ?? []), fields: [], needsRecord: false, paged: false, readAgainSeconds: door.readAgainSeconds, revision: door.revision }));
      return { value: { app: given.app, name: given.app === 'fleet' ? 'Fleet' : 'People', purpose: 'For tests.', reads, actions, notOffered: door.speaks === 'today' ? [{ title: 'Revoke machine', why: 'needs you, signed in' }] : notOffered } };
    },
    async run_action(given, gone) {
      const at = now(), last = door.made ??= [];
      while (last[0] <= at - 60e3) last.shift();
      if (last.length >= door.most.aMinute || door.running >= door.most.atOnce) {
        door.turnedAway = (door.turnedAway ?? 0) + 1;
        return refused('try_again', { retryAfterSeconds: Math.max(1, last.length >= door.most.aMinute ? Math.ceil((last[0] + 60e3 - at) / 1000) : 1) });
      }
      last.push(at);
      door.running = (door.running ?? 0) + 1;
      try { return await act(given, gone); } finally { door.running--; }
    },
  };
  // An action that ends in an answer or a refusal.
  async function act(given, gone) {
    const step = { app: given.app, task: given.task, record: given.record, statement: given.request, surface: given.surface };
    const end = (status, answer) => {
      door.work.push({ ...step, status });
      const n = door.work.length, ids = { goal: `g${n}`, run: `r${n}`, step: `s${n}` };
      if (answer.refused) answer.refused.work = ids;
      else answer.value.work = ids;
      return answer;
    };
    const no = (code, more) => end('refused', refused(code, more));
    if (!given.request?.trim() || !['page', 'chat'].includes(given.surface)) return refused('invalid_input', { inputs: ['request'] });
    // What was asked for as it is now: the action, its record, or why not.
    const look = () => {
      const a = ACTIONS[given.task];
      if (door.lacks.includes(given.app)) return { not: no('not_allowed') };
      if (!spoken(a) || a.app !== given.app) return { not: no('not_offered') };
      const record = a.type ? recordOf(a.type, given.record) : null;
      if (a.type && !record) return { not: no('not_allowed') };
      if (!a.open(record)) return { not: no(given.task.startsWith('fleetPause') && keeps(record) && !record.revoked ? 'stale_offer' : 'not_allowed') };
      if (a.touch && !door.asks) return { not: no('not_allowed', { message: 'This is not possible here just now.' }) };
      if (given.revision !== undefined && given.revision !== door.revision) return { not: no('stale_offer') };
      const inputs = given.inputs ?? {}, wants = typeof a.inputs === 'function' ? a.inputs(record) : a.inputs ?? [];
      const wrong = [...wants.filter(i => (inputs[i.name] === undefined ? i.required : typeof inputs[i.name] !== 'string' || (i.choices && !i.choices.includes(inputs[i.name])))).map(i => i.name),
        ...Object.keys(inputs).filter(n => !wants.some(i => i.name === n))];
      if (wrong.length) return { not: no('invalid_input', { inputs: wrong }) };
      return { a, record, inputs };
    };
    // The app's own no, which names no inputs. It can say why in a sentence.
    const refuses = ({ a, record, inputs }) => {
      const why = a.no?.(record, inputs);
      return why ? (Array.isArray(why) ? no(why[0], { message: why[1] }) : no(why)) : null;
    };
    const wordsOf = ({ a, record, inputs }) => copy(a.touch(record, inputs));
    let what = look();
    if (given.approval === undefined) {
      if (what.not) return what.not;
      const not = refuses(what);
      if (not) return not;
      if (what.a.touch) {
        const id = `ap${Object.keys(door.approvals).length + 1}`, words = wordsOf(what), expires = stamp(now() + 600e3);
        const url = door.url ?? `https://id.example.test/approve?request=${id}`;
        door.approvals[id] = { id, ...words, url, expires, state: 'waiting', digest: digest(given, words), told: [] };
        return { value: { done: false, approval: { id, ...words, url, expires } } };
      }
    } else {
      // The same call in the same words is waited for, and everything is looked
      // at again once the person has decided.
      if (what.not) return what.not;
      // An input that is wrong now was right when the person was asked.
      const saysNo = what.a.no?.(what.record, what.inputs);
      if (saysNo) return [saysNo].flat()[0] === 'invalid_input' ? no('approval_ended') : refuses(what);
      const words = wordsOf(what), a = door.approvals[given.approval];
      if (!a || !same(a.digest, digest(given, words))) return no('approval_ended');
      if (a.state === 'waiting' && Date.parse(a.expires) > now()) {
        door.held = (door.held ?? 0) + 1;
        try {
          if (door.held > door.most.held) return refused('waiting', { retryAfterSeconds: 5 });
          await Promise.race([new Promise(go => a.told.push(go)), new Promise(go => setTimeout(go, door.holdFor)), gone]);
        } finally { door.held--; }
      }
      if (Date.parse(a.expires) <= now() && a.state === 'waiting') a.state = 'ended';
      if (a.state === 'waiting') return refused('waiting');
      if (a.state === 'declined') { a.state = 'ended'; return no('declined'); }
      if (a.state !== 'approved') return no('approval_ended');
      a.state = 'ended';
      what = look();
      if (what.not) return what.not;
      const then = what.a.no?.(what.record, what.inputs);
      if (then && [then].flat()[0] !== 'invalid_input') return refuses(what);
      if (then || !same(words, wordsOf(what))) return no('approval_ended', { message: CHANGED });
    }
    what.a.run(what.record, what.inputs);
    door.touched();
    return end('done', { value: { done: true, changed: what.a.changes } });
  }
  const digest = ({ app, task, record, inputs, revision }, words) => ({ who: door.viewer, app, task, record: record ?? '', inputs: inputs ?? {}, revision: revision ?? '', words });
  // What the person does on the instance's own page.
  door.decide = (id, how = 'approved') => {
    const a = door.approvals[id ?? Object.keys(door.approvals).at(-1)];
    if (a?.state === 'waiting') a.state = how;
    a?.told.splice(0).forEach(go => go());
  };

  // ── How the assistant hands an answer of the door to a page ──

  // A refusal and a failure are errors of the tool, so the call is turned down
  // with the answer inside.
  const settle = answer => {
    const text = JSON.stringify(answer);
    const result = { content: [{ type: 'text', text }] };
    if (answer.value !== undefined) return { ...result, payload: JSON.parse(text) };
    throw { code: 'tool_error', server: SERVER, message: text, result: { ...result, isError: true } };
  };

  // asked: a page's own callTool, for which the assistant may ask the viewer. A watch
  // never asks.
  const run = async (tool, given, asked, signal) => {
    const gone = new Promise(go => signal?.addEventListener('abort', go));
    await (door.latency ? new Promise(go => setTimeout(go, door.latency * (0.6 + Math.random() * 0.8))) : null);
    if (door.assistant && !(asked && door.assistant.allowsWhenAsked)) {
      const { allowsWhenAsked, ...error } = door.assistant;
      throw { server: SERVER, message: 'turned down', ...error };
    }
    const other = [given?.task, `${tool} ${given?.app}`, tool].map(key => door.instead[key]).find(some => some?.length)?.shift();
    if (other?.code) throw { server: SERVER, message: 'turned down', ...other };
    if (other?.never) return new Promise(() => {});
    if (tool === 'run_action' && door.holding) await new Promise(go => (door.release = go));
    const answer = other?.after ? (await answers[tool](given ?? {}, gone), other.after) : other ?? await answers[tool](given ?? {}, gone);
    if (answer.code) throw { server: SERVER, message: 'turned down', ...answer };
    if (signal?.aborted) throw { code: 'cancelled', server: SERVER, message: 'cancelled' };
    return settle(answer);
  };

  let kept = [];
  const keep = (tool, given, result) => { kept = [...kept.filter(k => !(k.tool === tool && same(k.input, given))), { tool, input: copy(given), result, at: performance.now() }]; };
  const DENIALS = ['needs_reauth', 'server_not_connected', 'blocked_by_policy', 'approval_required', 'not_in_manifest'];

  const deliver = async watch => {
    let event;
    try {
      const result = await run(watch.tool, watch.input);
      keep(watch.tool, watch.input, result);
      event = { type: 'data', result };
    } catch (error) {
      if (DENIALS.includes(error.code)) kept = [];
      event = { type: 'error', error };
    }
    if (door.watches.includes(watch)) watch.handler(event);
  };

  const mcp = Object.freeze({
    async callTool(server, tool, given, options) {
      const { signal, ...rest } = options ?? {};
      door.calls.push({ server, tool, input: copy(given), options: copy(rest), at: performance.now() });
      if (server !== SERVER) throw { code: 'server_not_connected', server, message: 'no such connector' };
      const result = await run(tool, given, true, signal);
      if (tool !== 'run_action' && options?.cache !== false) {
        keep(tool, given, result);
        door.watches.filter(w => w.tool === tool && same(w.input, given)).forEach(w => w.handler({ type: 'data', result }));
      }
      return result;
    },
    watchTool(server, tool, given, handler, options = {}) {
      door.calls.push({ server, tool, input: copy(given), options: copy(options), watch: true, at: performance.now() });
      const watch = { server, tool, input: copy(given), handler, every: options.refetchInterval };
      door.watches.push(watch);
      const had = kept.find(k => k.tool === tool && same(k.input, given));
      const stale = !had || performance.now() - had.at > (options.cache?.staleTime ?? 0);
      if (had) queueMicrotask(() => { if (door.watches.includes(watch)) handler({ type: 'data', result: { ...had.result, cache: { storedAt: Date.now(), revalidating: stale } } }); });
      if (stale) deliver(watch);
      const timer = door.live && setInterval(() => document.hidden || deliver(watch), options.refetchInterval);
      return () => { clearInterval(timer); door.watches = door.watches.filter(w => w !== watch); };
    },
    async invalidate(server, tool, given) { door.watches.filter(w => w.tool === tool && same(w.input, given)).forEach(deliver); },
    async listTools() {
      door.lists++;
      const gone = door.assistant?.code === 'server_not_connected';
      return { servers: gone ? [] : [{ server: SERVER, authStatus: door.assistant?.code === 'needs_reauth' ? 'needs_reauth' : door.authStatus, tools: Object.keys(answers).map(name => ({ name, description: '' })) }] };
    },
  });

  // The passing of an interval, for every watch.
  door.poll = async (seconds = 30) => {
    door.shift += seconds * 1000;
    await Promise.all(door.watches.map(deliver));
  };

  // A company to look at. All of it is made up.
  door.fill = (big = false) => {
    Object.assign(door, {
      people: [
        { id: 'u1', name: 'Sam Rivera', email: 'sam@example.test', role: 'owner' },
        { id: 'u2', name: 'Ana Flores', email: 'ana@example.test', role: 'developer' },
        { id: 'u3', name: 'Leo Marsh', email: 'leo@example.test', role: 'member' },
        { id: 'u4', name: 'Priya Nair', email: 'priya@example.test', role: 'admin' },
        { id: 'u5', name: 'Tomasz Zieliński', email: 'tomasz@example.test', role: 'member' },
        { id: 'u6', name: 'ليلى حداد', email: 'layla@example.test', role: 'viewer' },
      ],
      groups: [
        { id: 'g1', name: 'Example LLC', kind: 'company', people: [] },
        { id: 'g2', name: 'Build team', kind: 'custom', people: ['u2', 'u3'] },
        { id: 'g3', name: 'Support', kind: 'custom', people: ['u5'] },
      ],
      invitations: [{ id: 'i1', email: 'noor@example.test', role: 'member', groups: ['g3'], expires: stamp(now() + 6 * 864e5), delivery: 'page' }],
      chosen: { small: ['qwen3.5:4b'], medium: ['qwen3.5:14b'], large: [] },
      machines: [
        { id: 'm1', owner: 'u1', name: 'Studio Mac', online: true, chip: 'Apple M4 Max', memory: 64, system: 'macOS 26.1', models: ['qwen3.5:4b', 'qwen3.5:14b'], seen: stamp(now() - 9e3), shares: { inference: [{ kind: 'group', id: 'g2' }] } },
        { id: 'm2', owner: 'u1', name: 'MacBook Pro', online: true, chip: 'Apple M3 Pro', memory: 36, system: 'macOS 26.1', models: ['gemma4:12b'], seen: stamp(now() - 14e3) },
        { id: 'm3', owner: 'u2', name: 'Mac mini', paused: true, chip: 'Apple M4', memory: 24, system: 'macOS 15.7', models: ['qwen3.5:4b'], shares: { inference: [{ kind: 'person', id: 'u1' }, { kind: 'person', id: 'u9' }] } },
        { id: 'm4', owner: 'u1', name: 'Attic', online: false, chip: 'Apple M1', memory: 16, system: 'macOS 14.6', models: ['qwen3.5:4b'], seen: stamp(now() - 2 * 864e5) },
      ],
    });
    if (big) {
      for (let i = 10; i < 40; i++) door.people.push({ id: `u${i}`, name: `Person ${i}`, email: `person${i}@example.test`, role: 'member' });
      for (let i = 10; i < 18; i++) door.groups.push({ id: `g${i}`, name: `Group ${i}`, kind: 'custom', people: [`u${i}`, `u${i + 1}`] });
      for (let i = 10; i < 24; i++) door.machines.push({ ...door.machines[0], id: `m${i}`, name: `Render node ${i}`, shares: {} });
    }
  };
  // Each role as this page meets it where an instance has two owners: who looks, and which
  // of the two apps they do not have. A role on the instance gives Fleet, but for one that
  // only looks, and that is what an Organization Owner has there unless they were given more.
  const AS = { 'Instance Owner': ['u1'], 'Organization Owner': ['u1', 'fleet'], Developer: ['u2'], Admin: ['u4'], Member: ['u3'], Viewer: ['u6', 'fleet'] };
  door.as = role => {
    if (!AS[role]) throw new Error(`nobody here is a ${role}`);
    if (!door.people.length) door.fill();
    [door.viewer, ...door.lacks] = AS[role];
  };
  // A new Mac runs the command and its owner touches there.
  door.arrive = (more = {}) => {
    door.machines.push({ id: `m${door.machines.length + 20}`, owner: door.viewer, name: door.expect?.name || 'Local worker', online: true, chip: 'Apple M4', memory: 32, system: 'macOS 26.1', models: ['qwen3.5:4b'], seen: stamp(now()), ...more });
    door.expect = null;
    door.touched();
  };

  window.claude = Object.freeze({ use: async name => (name === 'mcp' && !door.noMcp ? mcp : null) });
})();
