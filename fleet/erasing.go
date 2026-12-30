package fleet

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/MemQL/OS/internal/erasing"
)

// What becomes of the app's records when somebody is erased.
func init() {
	erasing.Register("fleet", erasing.Answer{
		Tables: map[string]string{
			"fleet_account":     "settings of the organization, and names nobody",
			"fleet_call":        "goes: what they asked, and what their computers answered",
			"fleet_cockpit":     "a setting, and names nobody",
			"fleet_device":      "goes: their computers; who removed another one stays, by the id",
			"fleet_expected":    "goes: a computer that they were about to add",
			"fleet_invite":      "goes: a code of theirs",
			"fleet_machine":     "goes: their computers, and that another one was lent to them",
			"fleet_presence":    "goes: when their computers were last there",
			"fleet_throttle":    "tries by an address of the network, gone after a minute",
			"fleet_workstation": "goes: their reservations and backup evidence",
			"fleet_ws_download": "goes: temporary addresses for their reservations",
			"fleet_ws_rebuild":  "goes: requests to replace their computers",
			"fleet_ws_profile":  "organization settings, names nobody",
			"fleet_ws_counter":  "next computer number, names nobody",
		},
		Erases: erases,
	})
}

// erases takes somebody's computers and what they asked. A call and its computer go together,
// since the queue does not start with one that names a computer it does not know.
func erases(ctx context.Context, tx *sql.Tx, person string, _ []string) error {
	if there, err := erasing.Has(ctx, tx, "fleet_account"); err != nil || !there {
		return err
	}
	// The gate that every change of an account's computers takes (with).
	if _, err := tx.ExecContext(ctx, "SELECT account FROM fleet_account ORDER BY account FOR UPDATE"); err != nil {
		return err
	}
	// Older installations may have Fleet but no workstation tables yet.
	// Remove dependent records before the device they reference. Never
	// rewind the instance name counter, even after the last reservation.
	if there, err := erasing.Has(ctx, tx, "fleet_workstation"); err != nil {
		return err
	} else if there {
		for step, stmt := range []string{
			`DELETE FROM fleet_ws_download WHERE workstation IN (SELECT id FROM fleet_workstation WHERE person=$1)`,
			`DELETE FROM fleet_ws_rebuild WHERE person=$1 OR workstation IN (SELECT id FROM fleet_workstation WHERE person=$1)`,
			`DELETE FROM fleet_workstation WHERE person=$1`,
		} {
			if _, err := tx.ExecContext(ctx, stmt, person); err != nil {
				return fmt.Errorf("erase workstation step %d: %w", step, err)
			}
		}
	}
	const theirs = `(SELECT account, id FROM fleet_machine WHERE payload::jsonb->'owner'->>'Person' = $1)`
	for what, stmt := range []string{
		`DELETE FROM fleet_call c WHERE payload::jsonb->'actor'->>'Person' = $1
			OR EXISTS (SELECT 1 FROM ` + theirs + ` m WHERE m.account = c.account AND m.id = c.payload::jsonb->'machine'->>'ID')`,
		`DELETE FROM fleet_presence WHERE (account, id) IN ` + theirs,
		`DELETE FROM fleet_device WHERE (account, id) IN ` + theirs,
		`DELETE FROM fleet_machine WHERE (account, id) IN ` + theirs,
		`DELETE FROM fleet_invite WHERE person = $1`,
		`DELETE FROM fleet_expected WHERE person = $1`,
		`UPDATE fleet_machine SET payload = jsonb_set(payload::jsonb, '{share,People}', (payload::jsonb->'share'->'People') - $1::text)::text
			WHERE jsonb_typeof(payload::jsonb->'share'->'People') = 'array' AND payload::jsonb->'share'->'People' ? $1::text`,
		`SELECT pg_notify('fleet_ready', '') WHERE $1::text <> ''`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, person); err != nil {
			return fmt.Errorf("step %d: %w", what, err)
		}
	}
	return nil
}
