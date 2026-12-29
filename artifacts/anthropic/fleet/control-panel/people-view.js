// People and groups: who is in the company, in which groups, with which role,
// and what of the machines each of them can use. Groups are the places here,
// and people are what one puts into them.
import { h, name, icon, iconButton, button, openMenu, memory, onKeys, clock, day, count, list } from './kit/ui.js';
import { offerPlace, foot } from './kit/drag.js';
import { roster, token, sign, plain, MANY } from './kit/people.js';
import { card, standing, needsPerson } from './kit/approval.js';
import { unread } from './kit/live.js';
import { elsewhere } from './kit/focus.js';
import { sent, heldBack, NOT_HERE } from './fields.js';

const title = text => String(text ?? '').charAt(0).toUpperCase() + String(text ?? '').slice(1);
const does = (row, intent) => Array.isArray(row?.may) && row.may.includes(intent);
const TASK = {
  setRole: 'peopleSetRole.setRole', add: 'peopleGroupAdd.add', takeOut: 'peopleGroupRemove.takeOut',
  rename: 'peopleGroupRename.rename', archive: 'peopleGroupArchive.archive', callOff: 'peopleCallOff.callOff',
};

const narrow = matchMedia('(max-width: 560px)');
const FOLDED = 5;   // so many groups or more are folded on a phone
const A_GROUP = 10; // so many people of a group are drawn, and all when asked
const A_PART = 60;  // the people of the company are drawn in such parts
const ADDRESS = 100; // so many characters of an address can be invited: the approval shows it whole

export function peopleView({ con, hand, lives, acts, offer, barred, passkey, say, paint, ways, todo, machines }) {
  // naming, renaming: a field for the name of a group that is open; unfolded
  // and whole: the groups that somebody opened; opening: whose roles are asked for.
  const nothing = () => ({ inviting: null, naming: null, renaming: null, opening: null, wanted: '', drawn: A_PART, unfolded: new Set(), whole: new Set() });
  const state = nothing();
  narrow.addEventListener('change', paint);

  // The rows of a reading, and each by its id. A company can have thousands.
  const had = new Map();
  const read = key => {
    const from = lives[key].rows;
    if (had.get(key)?.from !== from) {
      const rows = (from ?? []).map(r => ({ ...r.fields, id: r.id }));
      had.set(key, { from, rows, by: new Map(rows.map(r => [r.id, r])) });
    }
    return had.get(key);
  };
  const rows = key => read(key).rows;
  const personOf = id => read('people').by.get(id);
  const groupOf = id => read('groups').by.get(id);
  const groupName = id => groupOf(id)?.name ?? 'a group';
  const roles = () => rows('roles').map(r => ({ ...r, name: title(r.name) }));
  const roleOf = person => roles().find(r => r.id === person.role) ?? { id: person.role, name: title(person.role) };
  const who = p => ({ kind: 'person', id: p.id, name: p.name || p.email || 'Somebody' });
  // A row says what this person may do with it, and the connector whether that
  // can be done from here at all.
  const can = (row, intent) => does(row, intent) && acts('people', TASK[intent]);
  // Nobody can be put into a group, or be given a role, by somebody they do
  // not rank below. The instance decides it for each person.
  const below = p => !!p && !p.me && ['add', 'setRole', 'takeOut'].some(intent => does(p, intent));
  const invited = email => rows('invitations').filter(i => i.email?.toLowerCase() === email.toLowerCase());

  // Whether the groups are in sight. Where the person has pressed for one, this leads there.
  const inSight = pressed => { if (pressed) location.hash = '#people'; return pressed || !!document.querySelector('.directory'); };

  const kinds = {
    invite: {
      // An older invitation of the same address says nothing of this one.
      holds: c => invited(c.inputs.email).some(i => !c.with.had.includes(i.id)),
      alone: true,
      there: 'This address has an open invitation now.',
      mend({ inputs: { email, role, group = '' } }, why) {
        if (state.inviting || !document.querySelector('.directory')) return false;
        state.inviting = { email, role, group, wrong: why };
        keepDraft();
        return true;
      },
      // The link opens the company to whoever has it, so it is shown only where
      // the person approved, and never comes to this page.
      done: ({ inputs, approval, with: { had } }) => {
        const how = sent(invited(inputs.email).find(i => !had.includes(i.id))), by = new Date(approval?.expires ?? NaN);
        say([name(inputs.email), {
          page: ` is invited. The link for them is on the page where this was approved. Copy it there${isNaN(by) ? '' : ` by ${clock(by)}`} and send it to them.`,
          email: ' is invited. The invitation was sent by email.',
          failed: ' is invited, but the email could not be sent.',
        }[how] ?? ' is invited.'], { stays: true });
      },
    },
    callOff: {
      holds: c => !!lives.invitations.rows && !rows('invitations').some(i => i.id === c.record),
      done: ({ with: { email } }) => say(['The invitation of ', name(email), ' was called off.']),
    },
    setRole: {
      holds: c => personOf(c.record)?.role === c.inputs.role,
      done: ({ record, with: { person, to, was } }) => say([name(person.name), ` is now ${to.name}.`],
        was.id && { act: { text: 'Change back', run: () => { const p = personOf(record); if (p) setRole(p, was); } } }),
    },
    add: {
      holds: c => !!groupOf(c.record)?.people?.includes(c.inputs.person),
      done: ({ record, with: { group, person } }) => say([name(person.name), ' is in ', name(group.name), ' now.'],
        { act: { text: 'Undo', run: () => { const g = groupOf(record); if (g) takeOut(g, person); } } }),
    },
    takeOut: {
      holds: c => !!groupOf(c.record) && !groupOf(c.record).people?.includes(c.inputs.person),
      done: ({ record, with: { group, person } }) => say([name(person.name), ' is no longer in ', name(group.name), '.'],
        below(personOf(person.id)) && canPut() && { act: { text: 'Add again', run: () => { const g = groupOf(record); if (g) add(g, person); } } }),
    },
    create: {
      typed: true,
      mend: (c, wrong, pressed) => {
        if (!inSight(pressed) || (state.naming && !pressed)) return false;
        state.naming = { draft: c.inputs.name, wrong, back: !pressed };
        return true;
      },
      holds: c => !c.with.had && rows('groups').some(g => g.name === c.inputs.name),
      done: ({ inputs }) => say(['The group ', name(inputs.name), ' is there. Put people into it.']),
    },
    renameGroup: {
      typed: true,
      holds: c => groupOf(c.record)?.name === c.inputs.name,
      moved: c => ![undefined, c.with.was, c.inputs.name].includes(groupOf(c.record)?.name),
      mend: (c, wrong, pressed) => {
        if (!groupOf(c.record) || !inSight(pressed) || (state.renaming && !pressed)) return false;
        state.renaming = { id: c.record, was: c.with.was, draft: c.inputs.name, wrong, back: !pressed };
        return true;
      },
      done: ({ record, inputs, with: { was } }) => say([name(was), ' is now called ', name(inputs.name), '.'], { act: { text: 'Undo', run: () => { const g = groupOf(record); if (g) renameGroup(g, was); } } }),
    },
    // A list without any group is that of somebody whose role went away.
    archive: { holds: c => rows('groups').length > 0 && !groupOf(c.record), done: ({ with: { group } }) => say(['The group ', name(group.name), ' was archived.']) },
  };

  const run = change => ways.run({ app: 'people', ...change });
  const onGroup = (g, task, more) => ({ task, record: g.id, recordType: 'group', stamp: JSON.stringify([g.name, g.people, g.may]), ...more });
  const group = g => ({ id: g.id, name: g.name });
  const add = (g, p) => run(onGroup(g, 'peopleGroupAdd.add', { key: `add:${g.id}:${p.id}`, kind: 'add', inputs: { person: p.id }, request: `Add ${p.name} to ${g.name}`, with: { group: group(g), person: who(p) } }));
  const takeOut = (g, p) => run(onGroup(g, 'peopleGroupRemove.takeOut', { key: `takeOut:${g.id}:${p.id}`, kind: 'takeOut', inputs: { person: p.id }, request: `Take ${p.name} out of ${g.name}`, with: { group: group(g), person: who(p) } }));
  const renameGroup = (g, to) => run(onGroup(g, 'peopleGroupRename.rename', { key: `renameGroup:${g.id}`, kind: 'renameGroup', inputs: { name: to }, request: `Rename the group ${g.name} to ${to}`, with: { was: g.name } }));
  const archive = g => run(onGroup(g, 'peopleGroupArchive.archive', { key: `archive:${g.id}`, kind: 'archive', request: `Archive the group ${g.name}`, with: { group: group(g) } }));
  const create = called => run({ task: 'peopleGroupCreate.create', key: 'create', kind: 'create', inputs: { name: called }, request: `Create the group ${called}`, with: { had: rows('groups').some(g => g.name === called) } });
  const setRole = (p, to) => run({
    task: 'peopleSetRole.setRole', record: p.id, recordType: 'person', stamp: JSON.stringify([p.role, p.may]), key: `role:${p.id}`, kind: 'setRole', inputs: { role: to.id },
    request: `Make ${who(p).name} ${to.name}`, with: { person: who(p), to: { id: to.id, name: to.name }, was: { id: p.role, name: roleOf(p).name } },
  });
  const callOff = i => run({ task: 'peopleCallOff.callOff', record: i.id, recordType: 'invitation', key: `callOff:${i.id}`, kind: 'callOff', request: `Call off the invitation of ${i.email}`, with: { email: i.email } });

  // ── Groups ──

  function takes(g, item) {
    if (item.kind !== 'person') return null;
    const p = personOf(item.id);
    if (g.kind === 'company') return 'Everybody is in it already';
    if (!p) return null;
    if (g.people?.includes(p.id)) return p.me ? 'You are in it already' : `${item.name} is in it already`;
    if (ways.busy(`add:${g.id}:${p.id}`)) return 'Waiting for you';
    if (!can(g, 'add')) return does(g, 'add') ? NOT_HERE : 'Your role cannot change it';
    if (p.me) return 'Nobody can add themselves';
    if (!below(p)) return `${item.name} does not rank below you`;
    return true;
  }

  const canPut = () => rows('groups').some(g => can(g, 'add'));

  // A change of a group that needs the person has its card in it.
  const cardOf = key => { const c = ways.get(key); return needsPerson(c) && card(c, todo); };

  function groupBay(g) {
    const at = offerPlace(hand, { takes: item => takes(g, item), drop: item => { const p = personOf(item.id); if (p) add(g, { ...p, name: item.name }); } });
    const inside = (g.people ?? []).map(id => personOf(id) ?? { id, name: 'Somebody' });
    const waiting = ways.all().filter(c => c.kind === 'add' && c.record === g.id && !g.people?.includes(c.inputs.person));
    const renaming = state.renaming?.id === g.id && state.renaming;
    const items = [
      can(g, 'rename') && { text: 'Rename', detail: passkey('peopleGroupRename.rename').trim(), run: () => { state.renaming = { id: g.id, was: g.name }; paint(); } },
      can(g, 'archive') && { text: 'Archive', detail: `Ends what is shared with it.${passkey('peopleGroupArchive.archive')}`, run: () => archive(g) },
    ].filter(Boolean);
    const everybody = g.kind === 'company';
    // On a phone a long row of groups keeps the people out of reach, so each is
    // one line until somebody opens it or something in it waits for them.
    const folds = !everybody && narrow.matches && rows('groups').length >= FOLDED;
    const asks = waiting.length > 0 || ways.all().some(c => c.record === g.id && needsPerson(c));
    const open = !folds || asks || !!renaming || state.unfolded.has(g.id);
    // The sentence to approve has the new name in it, and how it ended does not.
    const renames = ways.get(`renameGroup:${g.id}`), renamed = needsPerson(renames) && [standing(renames) === 'stopped' && h('p', { key: 'renamed', dir: 'auto' }, renames.request), card(renames, todo)];
    const number = count(inside.length, 'person', 'people');
    const shown = state.whole.has(g.id) || inside.length <= A_GROUP + 2 ? inside : inside.slice(0, A_GROUP);
    const turn = () => { state.unfolded[state.unfolded.has(g.id) ? 'delete' : 'add'](g.id); paint(); };
    return h('section', { key: g.id, class: 'bay group', ...at.props, 'data-everybody': everybody, 'data-folded': !open, 'aria-label': `Group ${g.name}`, 'data-home': true, tabindex: -1 },
      h('header', {}, renaming ? field(renaming, { value: g.name, now: g.name !== renaming.was && g.name, label: 'Name of the group', back: `[data-more="${CSS.escape(g.id)}"]`, close: () => { state.renaming = null; }, take: to => { if (to !== g.name) renameGroup(g, to); }, but: g.id })
        : [folds ? h('h3', { key: 'fold' }, button({ class: 'fold', 'aria-expanded': open, 'data-here': (!open && at.open) || null, onclick: turn }, icon('down'), h('bdi', { class: 'name' }, g.name), h('span', { class: 'quiet' }, !open && at.why ? at.why : number)))
          : [h('h3', { key: 'name', dir: 'auto', title: g.name }, g.name), h('span', { key: 'n', class: 'quiet' }, everybody ? '' : number)],
        items.length > 0 && iconButton('more', `More for ${g.name}`, { key: 'more', 'data-more': g.id, disabled: ways.busy(`renameGroup:${g.id}`) && !needsPerson(ways.get(`renameGroup:${g.id}`)), 'aria-haspopup': 'menu', onclick: e => openMenu(e.currentTarget, { label: `More for ${g.name}`, items }) })]),
      cardOf(`archive:${g.id}`), renamed,
      everybody ? h('p', { key: 'all', class: 'quiet' }, `Everybody in the company is in it, always. ${count(rows('people').length, 'person', 'people')} now.`)
        : open && (inside.length > 0 || waiting.length > 0) && h('ul', { key: 'in' },
          shown.map(p => {
            const leaving = ways.get(`takeOut:${g.id}:${p.id}`);
            return token(who(p), {
              state: leaving ? (needsPerson(leaving) ? standing(leaving) : 'leaving') : null, note: p.me && 'you', more: needsPerson(leaving) && card(leaving, todo),
              // Only the connector knows who can be taken out, also of themselves.
              remove: !heldBack(g) && can(g, 'takeOut') && does(p, 'takeOut') && !needsPerson(leaving) && { label: `Take ${who(p).name} out of ${g.name}`, run: () => takeOut(g, who(p)) },
            });
          }),
          shown.length < inside.length && h('li', { key: 'all' }, button({ class: 'plain', onclick: () => { state.whole.add(g.id); paint(); } }, `Show all ${inside.length}`)),
          waiting.map(c => token(c.with.person, { state: standing(c), more: card(c, todo) }))),
      open && inside.length > 0 && heldBack(g) && g.may?.length > 0 && h('p', { key: 'back', class: 'quiet', dir: 'auto' }, `It holds back from its people: ${heldBack(g)}. So nobody can be taken out of it on this page.`),
      open && !everybody && (canPut() || !inside.length) && foot(at, at.open && ['Put ', name(hand.item.name), ' here'],
        !can(g, 'add') ? !inside.length && 'Nobody is in it.' : inside.length || waiting.length ? 'Drag more people here.' : 'Drag somebody here, or choose them and then this group.'));
  }

  // One name for a group to type: Enter or Save takes it, Escape leaves things
  // as they are. What is wrong with it is said here, before it is sent. at is
  // the state of the field, but the group that has the name already.
  function field(at, { value, now, label, id = 'group-name', back, close, take, but }) {
    const save = el => {
      const to = el.value.replace(/[\p{Cc}\p{Cf}]/gu, '').trim();
      at.wrong = rows('groups').some(g => g.id !== but && g.name.toLowerCase() === to.toLowerCase()) ? 'Another group has this name.' : '';
      if (at.wrong) { el.focus(); return paint(); }
      close();
      if (to) take(to);
      paint();
    };
    const end = () => { close(); paint(); };
    return h('div', { key: 'field', class: 'name-field', 'data-back': back },
      h('input', { id, value: at.draft ?? value, maxlength: 100, 'aria-label': label, 'aria-invalid': !!at.wrong, placeholder: label, dir: 'auto', autocomplete: 'off', made: el => { if (at.back && elsewhere(el)) return; el.focus(); el.select(); },
        oninput: () => { if (at.wrong) { at.wrong = ''; paint(); } }, onkeydown: onKeys(e => save(e.target), end) }),
      button({ class: 'main', onclick: e => save(e.currentTarget.closest('.name-field').querySelector('input')) }, 'Save'), button({ class: 'plain', onclick: end }, 'Cancel'),
      at.wrong && h('p', { class: 'wrong', role: 'alert' }, at.wrong),
      // Somebody else may have named it meanwhile, and is not overruled unawares.
      now && h('p', { role: 'status' }, 'It is called ', name(now), ' now.'));
  }

  // ── People ──

  // What of the machines somebody can use, as far as the viewer may see it.
  function uses(p) {
    const some = [];
    for (const m of machines() ?? []) {
      for (const c of m.capabilities ?? []) {
        const via = (c.shares ?? []).find(s => (s.kind === 'person' && s.id === p.id) || s.kind === 'everyone'
          || (s.kind === 'group' && !s.note && (groupOf(s.id)?.kind === 'company' || groupOf(s.id)?.people?.includes(p.id))));
        if (via) some.push([`${c.name} on `, name(m.name), via.kind === 'group' && [' through ', name(via.name ?? groupName(via.id))]]);
      }
    }
    return some;
  }

  // Which roles this person can be given. Not every role that the viewer may
  // give fits everybody, so the menu asks, a moment before it opens.
  const rolesFor = p => con.describe('people', p.id, 'person', JSON.stringify([p.role, p.may]))
    .then(d => d?.actions.get('peopleSetRole.setRole')?.inputs?.find(i => i.name === 'role')?.choices, () => null);

  function personRow(p) {
    const role = roleOf(p), going = ways.get(`role:${p.id}`), some = uses(p), me = who(p);
    const canChange = can(p, 'setRole') && rows('roles').length > 0;
    const inHand = hand.item?.kind === 'person' && hand.item.id === p.id;
    return h('li', { key: p.id, class: 'person' },
      h('button', { type: 'button', class: 'token', 'aria-pressed': inHand, 'data-held': inHand, 'data-from': canPut() ? `person.${p.id}` : null, 'data-person': p.id, title: me.name, disabled: !canPut(), about: canPut() ? { source: me } : null },
        sign(me), h('span', { class: 'token-text' }, h('span', { class: 'line-1' }, h('bdi', { class: 'name' }, me.name), p.me && h('small', {}, 'you')), p.email && p.name && h('small', { dir: 'auto' }, p.email))),
      canChange ? button({ class: 'role', disabled: ways.busy(`role:${p.id}`), 'aria-busy': state.opening === p.id, 'aria-haspopup': 'menu', 'aria-label': `Role of ${me.name}: ${role.name}`, onpointerenter: () => rolesFor(p), onfocus: () => rolesFor(p), onclick: async e => {
        const at = e.currentTarget, was = document.activeElement; // in Safari a press does not give a button the focus
        state.opening = p.id;
        paint();
        const open = await rolesFor(p), still = state.opening === p.id;
        if (still) { state.opening = null; paint(); }
        // Whoever has gone on to something else meanwhile gets no menu.
        if (still && at.isConnected && [at, was, document.body].includes(document.activeElement)) openMenu(at, {
          label: `Role of ${me.name}`, note: passkey('peopleSetRole.setRole') && 'A new role needs your passkey.',
          items: roles().filter(r => r.id === role.id || !open || open.includes(r.id)).map(r => ({ text: r.name, detail: r.says, checked: r.id === role.id, off: r.id === role.id, run: () => setRole(p, r) })),
        });
      } }, h('bdi', {}, role.name), icon('down')) : h('span', { class: 'role' }, h('bdi', {}, role.name)),
      some.length > 0 && h('p', { class: 'uses quiet' }, some.slice(0, 2).map((u, i) => [i > 0 && ', ', u]), some.length > 2 && ` and ${some.length - 2} more`),
      needsPerson(going) && h('div', { class: 'pending' }, h('p', {}, `From ${going.with.was.name} to ${going.with.to.name}`), card(going, todo)));
  }

  const keepDraft = () => memory.set('inviting', state.inviting);
  // What somebody new can be given. The connector names the roles, because an
  // invitation cannot give each one that this person may give, and may name the
  // groups. Where it does not, all of them are there.
  const choices = input => {
    const some = offer('peopleInvite.invite')?.inputs?.find(i => i.name === input)?.choices;
    return Array.isArray(some) && some.length ? some : null;
  };
  const newRoles = () => {
    const all = roles();
    return choices('role')?.map(id => all.find(r => r.id === id) ?? { id, name: title(id) }) ?? all;
  };
  // 'add' says that somebody of now can be put into a group. Where everybody is in
  // it, or nobody else is here yet, it still takes somebody new: that is so for
  // each group that this person may archive.
  const newGroups = () => {
    const some = choices('group');
    return rows('groups').filter(g => (some ? some.includes(g.id) : g.kind !== 'company' && (does(g, 'add') || does(g, 'archive'))));
  };

  function inviteForm() {
    const draft = state.inviting, all = newRoles(), groups = newGroups(), keep = keepDraft;
    // A draft can be older than what there is to choose from.
    if (!all.some(r => r.id === draft.role)) draft.role = (all.find(r => r.id === 'member') ?? all.at(-1)).id;
    if (draft.group && lives.groups.rows && !groups.some(g => g.id === draft.group)) draft.group = '';
    const end = () => { state.inviting = null; keep(); paint(); };
    const send = e => {
      const email = e.currentTarget.closest('.invite').querySelector('#invite-email');
      draft.wrong = !email.value.trim() || !email.checkValidity() ? 'That is not a whole email address.' : draft.email.length > ADDRESS ? `That address is too long. It can have at most ${ADDRESS} characters.` : '';
      if (draft.wrong) { email.focus(); return paint(); }
      const role = all.find(r => r.id === draft.role);
      run({ task: 'peopleInvite.invite', key: `invite:${draft.email}`, kind: 'invite', inputs: { email: draft.email, role: draft.role, ...(draft.group && { group: draft.group }) },
        request: `Invite ${draft.email} as ${role?.name ?? draft.role}${draft.group ? ` to ${groupName(draft.group)}` : ''}`, with: { email: draft.email, role: role?.name ?? draft.role, had: rows('invitations').map(i => i.id) } });
      end();
    };
    return h('div', { key: 'invite', class: 'invite', 'data-back': '#invite' },
      h('label', {}, 'Email address', h('input', { id: 'invite-email', type: 'email', value: draft.email, autocomplete: 'off', maxlength: 254, 'aria-invalid': !!draft.wrong, made: el => {
        // When it opens again by itself, somebody may be at something else already.
        if (draft.wrong && elsewhere(el)) return;
        el.focus();
        el.closest('.invite').scrollIntoView({ block: 'nearest' });
      }, oninput: e => { draft.email = e.target.value.trim(); draft.wrong = ''; keep(); paint(); }, onkeydown: onKeys(send, end) })),
      // A field gets its value once, so other choices are another field.
      h('label', {}, 'Role', h('select', { key: all.map(r => r.id).join(), id: 'invite-role', value: draft.role, onchange: e => { draft.role = e.target.value; keep(); paint(); } }, all.map(r => h('option', { key: r.id, value: r.id }, r.name)))),
      groups.length > 0 && h('label', {}, 'Group', h('select', { id: 'invite-group', value: draft.group ?? '', onchange: e => { draft.group = e.target.value; keep(); } }, h('option', { key: '', value: '' }, 'None'), groups.map(g => h('option', { key: g.id, value: g.id }, g.name)))),
      all.find(r => r.id === draft.role)?.says && h('p', { class: 'quiet' }, all.find(r => r.id === draft.role).says),
      draft.wrong && h('p', { class: 'wrong', role: 'alert' }, draft.wrong),
      !draft.wrong && draft.email && invited(draft.email).length > 0 && h('p', { role: 'status' }, 'This address already has an open invitation.'),
      h('div', { class: 'row' }, button({ class: 'main', onclick: send }, 'Invite'), button({ class: 'plain', onclick: end }, 'Cancel')));
  }

  function invitations() {
    const some = rows('invitations'), waiting = ways.all().filter(c => c.kind === 'invite'), { trouble } = lives.invitations;
    if (!some.length && !waiting.length && !trouble) return null;
    return h('section', { key: 'invitations', class: 'invitations' }, h('h3', {}, 'Invited'),
      trouble && !lives.invitations.rows && h('p', { key: 'trouble', class: 'quiet trouble' }, unread('The invitations', lives.invitations)), h('ul', {},
      waiting.map(c => h('li', { key: c.key, class: 'person' }, h('span', { class: 'token', 'data-state': standing(c) }, sign({ kind: 'person', name: '' }), h('span', { class: 'token-text' }, h('bdi', { class: 'name' }, c.with.email))), h('span', { class: 'role' }, h('bdi', {}, c.with.role)),
        h('div', { class: 'pending' }, needsPerson(c) ? card(c, todo, 'Leave that page open until this one says how the invitation goes out.') : h('p', { class: 'quiet busy' }, 'Asking')))),
      some.map(i => {
        const groups = (i.groups ?? []).map(g => groupOf(g)?.name).filter(Boolean), until = new Date(i.expires ?? NaN);
        return h('li', { key: i.id, class: 'person' },
          h('span', { class: 'token' }, sign({ kind: 'person', name: '' }), h('span', { class: 'token-text' }, h('bdi', { class: 'name', title: i.email }, i.email),
            h('small', {}, [roleOf(i).name, groups.length && list(groups), !isNaN(until) && `until ${day(until)}`, sent(i) === 'failed' && 'email not sent'].filter(Boolean).join(' · ')))),
          can(i, 'callOff') && button({ class: 'plain', disabled: ways.busy(`callOff:${i.id}`), 'aria-label': `Call off the invitation of ${i.email}`, onclick: () => callOff(i) }, 'Call off'));
      })));
  }

  const more = () => { state.drawn += A_PART; paint(); };

  // What a touch is needed for, where nobody can be asked for one. Only what
  // this person might have done is named.
  function notes() {
    const groups = intent => rows('groups').some(g => does(g, intent));
    const no = [
      barred('peopleInvite.invite') && 'inviting somebody',
      barred(TASK.setRole) && rows('people').some(p => does(p, 'setRole')) && 'changing a role',
      barred(TASK.add) && groups('add') && 'putting somebody into a group',
      barred(TASK.rename) && groups('rename') && 'renaming a group',
      barred(TASK.archive) && groups('archive') && 'archiving a group',
    ].filter(Boolean);
    return no.length > 0 && h('p', { key: 'notes', class: 'notes quiet' }, `${NOT_HERE}: ${list(no)}.`);
  }

  // others: what waits for the person and has no place of its own here.
  function show(others) {
    if (!lives.people.rows) {
      const { trouble } = lives.people;
      return h('section', { key: 'notice', class: 'notice' }, h('h2', { class: trouble ? '' : 'busy' }, trouble ? 'The people could not be read' : 'Reading the people'), h('p', {}, trouble ? unread('The people', lives.people).replace(/^The people could not be read\. /, '') : '\u00a0'));
    }
    const people = rows('people'), groups = [...rows('groups')].sort((a, b) => (b.kind === 'company') - (a.kind === 'company'));
    const wanted = plain(state.wanted.trim());
    const found = wanted ? people.filter(p => plain(`${p.name} ${p.email}`).includes(wanted)) : people;
    const canCreate = acts('people', 'peopleGroupCreate.create'), canInvite = acts('people', 'peopleInvite.invite') && newRoles().length > 0, inviting = canInvite && state.inviting;
    const bays = groups.map(groupBay), somebody = found.slice(0, state.drawn).map(personRow), asked = invitations();
    return h('div', { key: 'people', class: 'view people' },
      h('section', { class: 'stage', 'aria-label': 'Groups', 'data-home': true, tabindex: -1 },
        h('header', { class: 'part-top' }, h('h2', {}, 'Groups'), canCreate && !state.naming && button({ key: 'new', id: 'new-group', disabled: ways.busy('create'), onclick: () => { state.naming = {}; paint(); } }, icon('add'), 'New group')),
        others('people'),
        !lives.groups.rows && h('p', { key: 'trouble', class: 'quiet trouble' }, lives.groups.trouble ? unread('The groups', lives.groups) : ''),
        h('div', { class: 'groups' },
          state.naming && h('section', { key: 'naming', class: 'bay group wide' }, h('header', {}, field(state.naming, { value: '', label: 'Name of the group', id: 'new-group-name', back: '#new-group', close: () => { state.naming = null; }, take: create }))),
          bays),
        notes()),
      h('section', { class: 'directory', 'aria-label': 'People', 'data-home': true, tabindex: -1 },
        h('header', { class: 'part-top' }, h('h2', {}, 'People'), canInvite && !inviting && button({ key: 'invite', id: 'invite', onclick: () => { state.inviting = { email: '', role: '', group: '' }; paint(); } }, icon('add'), 'Invite')),
        inviting && inviteForm(),
        people.length > MANY && h('label', { key: 'find', class: 'find' }, icon('search'), h('span', { class: 'unseen' }, 'Find a person'), h('input', { type: 'search', id: 'find-person', placeholder: 'Find', autocomplete: 'off', oninput: e => { Object.assign(state, { wanted: e.target.value, drawn: A_PART }); paint(); } })),
        h('ul', { key: 'all', 'data-keephand': true }, somebody,
          // The rest is drawn as soon as it comes near, or with a press.
          found.length > state.drawn && h('li', { key: 'more', class: 'more-rows', made: el => new IntersectionObserver(some => { if (some.at(-1).isIntersecting) more(); }, { rootMargin: '300px' }).observe(el) }, button({ class: 'plain', onclick: more }, `Show more of ${found.length}`))),
        !people.length ? h('p', { key: 'none', class: 'quiet' }, 'Your role does not show you who is in the company.') : !found.length && h('p', { key: 'none', class: 'quiet' }, 'Nobody by that name.'),
        lives.people.cut && h('p', { key: 'cut', class: 'quiet' }, `These are the first ${people.length}. There are more than fit here.`),
        asked),
      canPut() && !inviting && !state.naming && h('aside', { class: 'rail tray', 'aria-label': 'Pick somebody up', 'data-keephand': true },
        roster({ items: people.filter(below).map(p => ({ ...who(p) })), hand, wanted: state.sought, onWanted: w => { state.sought = w; paint(); }, empty: 'There is nobody to put into a group.' })));
  }

  return {
    kinds, show,
    clear() { Object.assign(state, nothing()); },
    // A draft of before the page was loaded anew, unless there is a newer one.
    restore(draft) { state.inviting ??= draft ?? null; },
    get drafting() { return !!state.inviting; },
  };
}
