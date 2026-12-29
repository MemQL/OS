package store

import (
	"context"
	"errors"
	"slices"

	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/view"
)

// draws are the ways to draw an account may choose. Canvas comes in a later
// milestone.
var draws = []string{"plain"}

// defaultDensity is the room of an account that has chosen none.
const defaultDensity = "normal"

// appearance is the answer of the appearance's operations: the account's
// look, way to draw and room as they now stand, and the looks and ways to
// draw it may choose.
type appearance struct {
	AccountID string   `json:"accountId"`
	Look      string   `json:"look"`
	Draw      string   `json:"draw"`
	Density   string   `json:"density"`
	Looks     []string `json:"looks"`
	Draws     []string `json:"draws"`
	MayManage bool     `json:"mayManage"`
}

// stance is an account's look, way to draw and room, and the first person
// who set them, as stored.
type stance struct {
	look, draw, density, firstSetBy string
}

// lookIDs are the ids of the looks that ship, in order.
func lookIDs() []string {
	var ids []string
	for _, l := range look.Looks() {
		ids = append(ids, l.ID)
	}
	return ids
}

// appearance reads or sets the account's appearance for the caller.
func (s *service) appearance(ctx context.Context, op string, args map[string]any) (appearance, error) {
	account, err := fullAccount(text(args, "accountId"))
	if err != nil {
		return appearance{}, err
	}
	ctx, failures, c, err := s.enter(ctx, account)
	if err != nil {
		return appearance{}, err
	}
	switch op {
	case opAppearanceRead:
		st, _ := s.readAppearance(ctx, account)
		if err := failures.Err(); err != nil {
			return appearance{}, err
		}
		return st.answer(c), nil
	case opAppearanceSet:
		if !c.mayWrite {
			return appearance{}, refusedChange()
		}
		lookID, isText := args["look"].(string)
		if _, known := look.ByID(lookID); !isText || !known {
			return appearance{}, invalid("a look of the instance, such as quiet")
		}
		draw, isText := args["draw"].(string)
		if !isText || !slices.Contains(draws, draw) {
			return appearance{}, invalid("a way to draw: plain")
		}
		density, isText := args["density"].(string)
		if args["density"] != nil && (!isText || !slices.Contains(view.Densities, density)) {
			return appearance{}, invalid("a room: compact, normal or roomy")
		}
		st, err := s.readAppearance(ctx, account)
		if err == nil {
			err = failures.Err()
		}
		if err != nil {
			return appearance{}, err
		}
		// Leaving the room out, or sending it as null, keeps the one stored.
		if density == "" {
			density = st.density
		}
		// The owner field keeps its first value; send it again rather than
		// lean on the engine to keep it.
		first := c.user
		if st.firstSetBy != "" {
			first = st.firstSetBy
		}
		if err := write(ctx, s.rows, saveAppearance, map[string]any{
			"recordId": appearanceRowID(account), "accountId": account, "look": lookID, "draw": draw, "density": density,
			"firstSetBy": first, "setBy": c.user, "setAt": s.stamp(),
		}); err != nil {
			return appearance{}, err
		}
		if err := failures.Err(); err != nil {
			return appearance{}, err
		}
		return stance{look: lookID, draw: draw, density: density, firstSetBy: first}.answer(c), nil
	}
	return appearance{}, errors.New("interface store: unknown operation " + op)
}

// readAppearance reads the account's appearance by its id, as the instance.
// With no row, a row of another account or a look, way to draw or room not
// known, the account has the first look, draws plain and has the room
// normal. On an error the defaults come back with it.
func (s *service) readAppearance(ctx context.Context, account string) (stance, error) {
	st := stance{look: look.Looks()[0].ID, draw: draws[0], density: defaultDensity}
	if s.reader == nil {
		return st, errors.New("interface store: no reader on this node")
	}
	id := appearanceRowID(account)
	row, found, err := s.reader.Get(ctx, appearanceConcept, id)
	if err != nil || !found || row.ID != id || text(row.Fields, "accountId") != account {
		return st, err
	}
	st.firstSetBy = text(row.Fields, "firstSetBy")
	if l := text(row.Fields, "look"); slices.Contains(lookIDs(), l) {
		st.look = l
	}
	if d := text(row.Fields, "draw"); slices.Contains(draws, d) {
		st.draw = d
	}
	if d := text(row.Fields, "density"); slices.Contains(view.Densities, d) {
		st.density = d
	}
	return st, nil
}

func (st stance) answer(c caller) appearance {
	return appearance{
		AccountID: c.account, Look: st.look, Draw: st.draw, Density: st.density,
		Looks: lookIDs(), Draws: slices.Clone(draws), MayManage: c.mayWrite,
	}
}
