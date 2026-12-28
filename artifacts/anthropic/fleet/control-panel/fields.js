// What the connector calls the things that were agreed on last. Where one of
// these names changes, it changes here and nowhere else.
const text = v => (typeof v === 'string' ? v.trim() : '');
const listed = v => (Array.isArray(v) ? v : v ? [v] : []).map(n => text(n?.says ?? n?.name ?? n)).filter(Boolean);

// fleetExpected.status: whether a machine is expected and until when, the name
// it gets, the one command for it, or why there is none, and what it needs.
export const expectation = f => f && { open: f.open === true, until: f.until ?? null, name: text(f.name), command: text(f.command), why: text(f.why), needs: listed(f.needs) };

// The input of fleetExpect.add. Without a name the machine names itself.
export const expected = name => (name ? { name } : undefined);

// peopleGroups.list: what a group takes away from whoever is in it, by name.
// While there is any, the connector lets no page take somebody out of it.
export const heldBack = f => text(f?.holdsBack);

// peopleInvitations.list: how an invitation went out. 'email': it was sent,
// 'page': its link is on the page where it was approved, 'failed': the email
// could not be sent. '' when nobody has said.
export const sent = f => (['email', 'page', 'failed'].includes(f?.delivery) ? f.delivery : '');

// describe_app, notOffered: what needs a touch where nobody can be asked for
// one. It comes with a reason and a title, which is made of what is done and to
// what. The answer is what to say of it, or '' when it is not so.
const TITLES = {
  'fleetLend.share': 'Share machine', 'fleetRemove.remove': 'Remove machine',
  'peopleInvite.invite': 'Invite invitation', 'peopleSetRole.setRole': 'SetRole person', 'peopleGroupAdd.add': 'Add group',
  'peopleGroupRename.rename': 'Rename group', 'peopleGroupArchive.archive': 'Archive group',
};
export const NOT_HERE = 'Not possible here just now';
export const notHere = (app, task) => (app?.notOffered.some(t => t.title === TITLES[task] && t.why === 'not possible here just now') ? 'This is not possible here just now.' : '');
