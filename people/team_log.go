package people

// team_log.go -- what happened with the people of the instance, in words: who was invited, came,
// signed in, got or lost a role, or went. The Engine keeps the log, and shows it to nobody by a
// query of theirs, so it is read here for the Owner and Managers. An entry that has no words here
// is not shown. An agent provider reads it for them, without from where anybody came.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
)

// happened is what the log says of a kind of entry.
type happened struct {
	says string
	// alone is what a Manager does not read: how the Owner comes back in, and to whom they hand on.
	alone bool
	// app is the one that registered it (RegisterLog), with what is told of it. Those here have none.
	app     string
	details []LogDetail
}

// LogReader is for whom the entries of an app are.
type LogReader int

const (
	LogForOwner           LogReader = iota + 1 // the Owner alone
	LogForOwnerAndManager                      // Managers too
)

type (
	// LogWords are what the log calls one kind of entry of an app, by the action that the app writes.
	LogWords struct {
		Action  string
		Says    string // such as "Changed a role"
		For     LogReader
		Details []LogDetail // what else is told of it; nothing that is not named here is
	}
	// LogDetail is a field in the detail of an entry, a text or a list of texts, and what stands
	// before it. A field with a person's name would keep it after they were erased.
	LogDetail struct{ Field, Label string }
)

// RegisterLog adds the entries of an app that is linked into the program, for its init. Each says for
// whom it is. The program does not start with one that says so wrongly, or that is there already.
func RegisterLog(app string, all ...LogWords) {
	for _, one := range all {
		_, there := inTheLog[one.Action]
		wrong := app == "" || one.Action == "" || there || strings.TrimSpace(one.Says) == "" || strings.Contains(one.Says, "_") ||
			one.For != LogForOwner && one.For != LogForOwnerAndManager ||
			slices.ContainsFunc(one.Details, func(d LogDetail) bool { return d.Field == "" || d.Label == "" })
		if wrong {
			panic(fmt.Sprintf("invalid or duplicate entry %q of the log, from the app %q", one.Action, app))
		}
		inTheLog[one.Action] = happened{says: one.Says, alone: one.For == LogForOwner, app: app, details: slices.Clone(one.Details)}
	}
}

// actionsFor are the entries that the Owner reads, or a Manager.
func actionsFor(owner bool) []string {
	actions := []string{}
	for _, action := range slices.Sorted(maps.Keys(inTheLog)) {
		if owner || !inTheLog[action].alone {
			actions = append(actions, action)
		}
	}
	return actions
}

var inTheLog = map[string]happened{
	"user_invitation_issued":  {says: "Invited somebody"},
	"user_invitation_revoked": {says: "Called an invitation off"},
	"user_registered":         {says: "Joined"},

	"person_removed":             {says: "Took somebody off the team"},
	"person_left":                {says: "Left the team"},
	"person_kept":                {says: "Kept somebody on the team"},
	"person_brought_back":        {says: "Brought somebody back"},
	"person_erased":              {says: "The data of somebody was erased"},
	"person_roles_changed":       {says: "Changed somebody's roles"},
	"person_permissions_changed": {says: "Changed what somebody may do beside their roles"},
	"user_suspended":             {says: "Suspended somebody"},
	"user_unsuspended":           {says: "Ended a suspension"},
	"user_display_name_changed":  {says: "Changed a name"},

	"team_role_created": {says: "Made a role"},
	"team_role_changed": {says: "Changed a role"},
	"team_role_reset":   {says: "Put a role back to its original"},
	"team_role_deleted": {says: "Deleted a role"},

	"manager_invited":          {says: "Invited somebody to be the Manager"},
	"manager_invitation_ended": {says: "The invitation to be the Manager ended"},
	"manager_named":            {says: "Became the Manager"},
	"manager_stopped":          {says: "Ended somebody's time as the Manager"},

	"app_records_downloaded":      {says: "Began to download the records of an app"},
	"app_records_download_whole":  {says: "Downloaded the records of an app to the end"},
	"app_records_download_broken": {says: "A download of the records of an app broke off"},

	"erasing_waits":   {says: "Erasing stopped and waits for the Owner"},
	"erasing_goes_on": {says: "Let erasing go on"},

	"session_created":               {says: "Signed in"},
	"session_revoked_admin":         {says: "Ended somebody's sign-in"},
	"passkey_registered":            {says: "Added a passkey"},
	"passkey_removed":               {says: "Removed a passkey"},
	"assistant_connect_approved":    {says: "Connected an agent provider"},
	"assistant_connection_ended":    {says: "Disconnected an agent provider"},
	"sign_in_policy_reset_by_admin": {says: "Let somebody sign in in every way again"},

	"way_back_started":          {says: "Began a way back for the Owner"},
	"way_back_link_sent":        {says: "The Owner was sent a link to come back"},
	"way_back_letter_sent":      {says: "The Owner was written to about a way back"},
	"way_back_letter_came_back": {says: "A letter to the Owner about a way back did not arrive"},
	"way_back_ended":            {says: "A way back for the Owner ended"},

	"ownership_accept":    {says: "Became the Owner"},
	"ownership_take_over": {says: "Took over as the Owner"},
	"ownership_transfer":  {says: "Handed the instance on"},
	"ownership_invite":    {says: "Invited somebody to be the next Owner", alone: true},

	"recovery_key_rotated":          {says: "Made a recovery key", alone: true},
	"recovery_key_revoked":          {says: "Ended a recovery key", alone: true},
	"recovery_key_asked":            {says: "Somebody came with a recovery key", alone: true},
	"recovery_key_day_began":        {says: "The day of a recovery key began", alone: true},
	"recovery_key_letter_came_back": {says: "The letter about a recovery key did not arrive", alone: true},
	"recovery_key_called_off":       {says: "A recovery key was called off", alone: true},
	"recovery_key_used":             {says: "Came back in with a recovery key", alone: true},
}

// entriesOfAPage is how many entries one page of the log has at most, and namesOfALine how many
// things a line of one names.
const (
	entriesOfAPage = 50
	namesOfALine   = 30
)

// theLog is a page of these entries, the newest first. A change that was refused or failed is left
// out, and a download that broke off is not: part of the records left. The session of an agent provider goes with the entry of its connection.
const theLog = `WITH entries AS (
	SELECT DISTINCT ON (id) id, payload FROM "MemoryNodes"
	WHERE concept = 'v1:identity:auditEvent' AND payload->>'action' IN (SELECT jsonb_array_elements_text($1::jsonb)) ORDER BY id, "createdAt" DESC)
SELECT id, (payload->>'occurredAt')::timestamptz, payload FROM entries
WHERE (coalesce(payload->>'outcome', '') IN ('', 'success') OR payload->>'action' = 'app_records_download_broken') AND NOT (payload->>'action' = 'session_created' AND coalesce(payload->'detail'->>'source', '') = 'assistant')
	AND ($2 = '' OR ((payload->>'occurredAt')::timestamptz, id) < (nullif($2, '')::timestamptz, $3))
ORDER BY 2 DESC, 1 DESC LIMIT $4`

// whoIsWho is the name of these people as they are stored now, which stays when they were erased.
const whoIsWho = `SELECT DISTINCT ON (id) id, coalesce(payload->>'displayName', '') FROM "MemoryNodes"
WHERE concept = 'v1:identity:user' AND id IN (SELECT 'v1:identity:user:' || jsonb_array_elements_text($1::jsonb)) ORDER BY id, "createdAt" DESC`

// everOwned are the people who are or were the Owner, with every address that they had.
const everOwned = `SELECT DISTINCT id, lower(coalesce(payload->>'primaryEmail', '')) FROM "MemoryNodes" WHERE concept = 'v1:identity:user'
	AND id IN (SELECT id FROM "MemoryNodes" WHERE concept = 'v1:identity:user' AND payload->>'role' = 'owner')`

// entry is one of the log as the Engine stores it.
type entry struct {
	ID          string         `json:"-"`
	At          time.Time      `json:"-"`
	Action      string         `json:"action"`
	ActorUserID string         `json:"actorUserId"`
	ActorEmail  string         `json:"actorEmail"`
	TargetType  string         `json:"targetType"`
	TargetID    string         `json:"targetId"`
	TargetEmail string         `json:"targetEmail"`
	SourceIP    string         `json:"sourceIP"`
	Detail      map[string]any `json:"detail"`
}

// about is the bare id of the person whom an entry is about, and "" where it is about nobody else
// than who did it.
func (e entry) about() string {
	person, _ := e.Detail["userId"].(string)
	if person == "" && e.TargetType == "user" {
		person = e.TargetID
	}
	if person = memql.BareShortId(person); person == memql.BareShortId(e.ActorUserID) {
		return ""
	}
	return person
}

// address is the one that an entry has, and whose it is: that of whom it is about, and with a
// sign-in that of who signed in.
func (e entry) address() (whose, address string) {
	if e.TargetEmail != "" {
		return e.about(), e.TargetEmail
	}
	if e.Action == "session_created" {
		return memql.BareShortId(e.ActorUserID), e.ActorEmail
	}
	return "", ""
}

// inWords are the things in a list of an entry as people read them: a role by its name, a
// permission in its words, and a person by their name.
func inWords(some any, names map[string]string) (words []string) {
	list, _ := some.([]any)
	for _, one := range list {
		switch one := one.(type) {
		case string:
			if strings.Contains(one, "/") {
				words = append(words, inItsWords(one).words())
			} else if name := names[memql.BareShortId(one)]; name != "" {
				words = append(words, name)
			}
		case map[string]any:
			name, _ := one["name"].(string)
			if id, _ := one["userId"].(string); name == "" {
				name = names[memql.BareShortId(id)]
			}
			if name != "" {
				words = append(words, name)
			}
		}
	}
	return words
}

// people are those whom an entry names anywhere.
func (e entry) people() []string {
	all := []string{memql.BareShortId(e.ActorUserID), e.about()}
	for _, of := range []string{"broughtIn", "kept", "people"} {
		list, _ := e.Detail[of].([]any)
		for _, one := range list {
			id, isID := one.(string)
			if fields, has := one.(map[string]any); has && !isID {
				id, _ = fields["userId"].(string)
			}
			all = append(all, memql.BareShortId(id))
		}
	}
	for _, of := range []string{"broughtInBy", "namedBy"} {
		id, _ := e.Detail[of].(string)
		all = append(all, memql.BareShortId(id))
	}
	return slices.DeleteFunc(all, func(id string) bool { return id == "" })
}

// details are the lines that say more of an entry, each with what it is about first.
func (e entry) details(names map[string]string) []string {
	lines := []string{}
	add := func(label string, words ...string) {
		if words = slices.DeleteFunc(words, func(word string) bool { return discovery.Shown(word) == "" }); len(words) > 0 {
			if more := len(words) - namesOfALine; more > 0 {
				words = append(words[:namesOfALine:namesOfALine], fmt.Sprintf("and %d more", more))
			}
			lines = append(lines, label+": "+strings.Join(words, ", "))
		}
	}
	text := func(name string) string { text, _ := e.Detail[name].(string); return text }
	if is := inTheLog[e.Action]; is.app != "" {
		for _, one := range is.details {
			words := []string{text(one.Field)}
			list, _ := e.Detail[one.Field].([]any)
			for _, item := range list {
				word, _ := item.(string)
				words = append(words, word)
			}
			add(one.Label, words...)
		}
		add("Agent provider", text("assistant"))
		return lines
	}
	if strings.HasPrefix(e.Action, "team_role_") {
		add("Role", text("name"))
		add("Was called", text("oldName"))
	}
	if e.Action == "user_display_name_changed" {
		add("Name", text("displayName"))
	}
	for _, list := range []struct{ name, label string }{
		{"roles", "Roles"}, {"permissions", "Beside the roles"}, {"given", "Given"}, {"taken", "Taken away"}, {"gained", "Can do now"}, {"lost", "Can't do any more"},
		{"people", "People who have it"}, {"broughtIn", "Whom they brought in"}, {"kept", "Kept"},
	} {
		add(list.label, inWords(e.Detail[list.name], names)...)
	}
	if instead, has := e.Detail["replacement"].(map[string]any); has {
		name, _ := instead["name"].(string)
		add("In its place", name)
	}
	add("Brought in by", names[memql.BareShortId(text("broughtInBy"))])
	add("Named by", names[memql.BareShortId(text("namedBy"))])
	add("Agent provider", text("assistant"))
	add("App", text("app"))
	for _, day := range []struct{ name, label string }{{"expiresAt", "Until"}, {"opensAt", "Opens on"}} {
		if at, err := time.Parse(time.RFC3339, text(day.name)); err == nil {
			add(day.label, at.UTC().Format("2 January 2006"))
		}
	}
	return lines
}

// reader is who reads the log. Only the Owner reads from where somebody came, and in a session of
// their own. Everybody else reads no address that is or was the Owner's, which owners has beside
// their ids.
type reader struct {
	owner, signedIn bool
	owners          map[string]bool
}

func (e entry) shown(to reader, names map[string]string) map[string]any {
	who := func(id string) any {
		if id == "" {
			return nil
		}
		return named{id, names[id]}
	}
	out := map[string]any{"id": e.ID, "at": e.At.UTC().Format(time.RFC3339), "says": inTheLog[e.Action].says,
		"by": who(memql.BareShortId(e.ActorUserID)), "about": who(e.about()), "details": e.details(names), "address": "", "from": "", "role": ""}
	if strings.HasPrefix(e.Action, "team_role_") {
		out["role"], _ = e.Detail["name"].(string)
	}
	whose, address := e.address()
	if to.owner || !to.owners[whose] && !to.owners[strings.ToLower(address)] {
		out["address"] = address
	}
	if to.owner && to.signedIn {
		out["from"] = e.SourceIP
	}
	return out
}

// logPage is the first of these entries that one page has room for, and the marker of the next page
// when there are more.
func logPage(entries []entry, to reader, names map[string]string) (map[string]any, error) {
	shown, size := []json.RawMessage{}, 0
	out := map[string]any{}
	for i, one := range entries {
		data, err := json.Marshal(one.shown(to, names))
		if err != nil {
			return nil, err
		}
		if size += len(data) + 1; i > 0 && (i == entriesOfAPage || size > bytesOfAPage) {
			last := entries[i-1]
			if out["next"], err = marker(last.At.UTC().Format(time.RFC3339Nano), last.ID); err != nil {
				return nil, err
			}
			break
		}
		shown = append(shown, data)
	}
	out["entries"] = shown
	return out, nil
}

// teamLog is what happened with the people, the newest first.
func (p *provider) teamLog(ctx context.Context, d *directory, args map[string]any) (any, error) {
	after, err := pageAfter(args)
	if err != nil {
		return nil, err
	}
	if after == nil {
		after = []string{"", ""}
	} else if _, err := time.Parse(time.RFC3339Nano, after[0]); err != nil || len(after) != 2 {
		return nil, errNoSuchPage
	}
	if p.db == nil {
		return nil, discovery.NotRead(errors.New("people: no database"))
	}
	owner := d.role == auth.AccountOwner
	entries, err := p.entries(ctx, actionsFor(owner), after)
	if err != nil {
		return nil, discovery.NotRead(err)
	}
	people := []string{}
	for _, one := range entries {
		people = append(people, one.people()...)
	}
	names, err := p.namesNow(ctx, people)
	if err != nil {
		return nil, discovery.NotRead(err)
	}
	to := reader{owner: owner, signedIn: d.signedIn, owners: map[string]bool{}}
	if !owner {
		if err := p.owned(ctx, to.owners); err != nil {
			return nil, discovery.NotRead(err)
		}
	}
	return logPage(entries, to, names)
}

func (p *provider) entries(ctx context.Context, actions, after []string) (all []entry, err error) {
	list, err := json.Marshal(actions)
	if err != nil {
		return nil, err
	}
	rows, err := p.db.QueryContext(ctx, theLog, string(list), after[0], after[1], entriesOfAPage+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one entry
		var payload []byte
		if err := rows.Scan(&one.ID, &one.At, &payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &one); err != nil {
			return nil, err
		}
		all = append(all, one)
	}
	return all, rows.Err()
}

// namesNow are the names of these people by their bare id.
func (p *provider) namesNow(ctx context.Context, people []string) (map[string]string, error) {
	slices.Sort(people)
	list, err := json.Marshal(slices.Compact(people))
	if err != nil {
		return nil, err
	}
	rows, err := p.db.QueryContext(ctx, whoIsWho, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[memql.BareShortId(id)] = name
	}
	return out, rows.Err()
}

// owned puts the bare id and the addresses of everybody who is or was the Owner into was.
func (p *provider) owned(ctx context.Context, was map[string]bool) error {
	rows, err := p.db.QueryContext(ctx, everOwned)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, address string
		if err := rows.Scan(&id, &address); err != nil {
			return err
		}
		was[memql.BareShortId(id)] = true
		if address != "" {
			was[address] = true
		}
	}
	return rows.Err()
}
