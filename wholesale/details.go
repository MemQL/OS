package wholesale

// details.go -- the fields a store declares beyond the application's own.
// The form's resolver answers them per post from the store's settings row;
// the submit builtin holds the details a post carries to that declaration
// again, and seals the fields the store seals before the one write.

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/wholesale/fields"
)

// Surface is a declaration as the shopper surface judges a post by it: a
// numeric field bounded by its two bounds. Sealing is the app's and not the
// surface's, so a sealed field is posted as any text is. No field is none.
func Surface(decl []fields.Field) []shopper.Field {
	if len(decl) == 0 {
		return nil
	}
	out := make([]shopper.Field, len(decl))
	for i, f := range decl {
		field := shopper.Field{Name: f.Name, Required: f.Required, MaxLength: f.MaxLength, Enum: slices.Clone(f.Enum),
			Numeric: f.Numeric, Bounded: f.Numeric, Format: f.Format}
		if f.Minimum != nil {
			field.Minimum = *f.Minimum
		}
		if f.Maximum != nil {
			field.Maximum = *f.Maximum
		}
		out[i] = field
	}
	return out
}

// extraFields is the application form's resolver. The shopper surface calls
// it on every post, as nobody, once the form's own fields passed, and many
// posts at once: it reads the declaration of the store the post arrived for,
// as the app itself, fresh from the store's settings row each time, keeps
// nothing between calls, and so a changed declaration holds from the next
// post. A store with no row, with a row of another organization than the
// site's, or a row that declares nothing, declares no field; a declaration
// that breaks a rule is an error, which the surface answers as failed.
func extraFields(ctx context.Context, exec shopper.Executor, site shopper.Site) ([]shopper.Field, error) {
	storeID := bareID(site.StoreID)
	if storeID == "" {
		return nil, nil
	}
	row, err := (&Provider{engine: exec}).settingsRowAt(checks(ctx), storeID)
	if err != nil {
		return nil, err
	}
	if account := bareID(trimmed(row["accountId"])); account == "" || account != bareID(site.AccountID) {
		return nil, nil
	}
	decl, err := declarationOf(row)
	if err != nil {
		return nil, err
	}
	return Surface(decl), nil
}

// declarationOf is the declaration a store's settings row holds, held to the
// rules, or none for no row.
func declarationOf(settings map[string]any) ([]fields.Field, error) {
	if settings == nil {
		return nil, nil
	}
	decl, err := fields.Parse(settings["applicationFields"])
	if err == nil {
		err = checkDeclaration(decl)
	}
	if err != nil {
		return nil, fmt.Errorf("wholesale: the store's declared fields cannot be used: %w", err)
	}
	return decl, nil
}

// checkDeclaration holds a declaration to the app's rules and to the shopper
// surface's, so one that is stored is one every post can be judged by.
func checkDeclaration(decl []fields.Field) error {
	if err := fields.Check(decl); err != nil {
		return err
	}
	return shopper.CheckExtraFields(applicationForm(), Surface(decl))
}

// detailsOf is the details a post carries: the one object the shopper
// surface hands the declared fields' values in, or none.
func detailsOf(args map[string]any) (map[string]any, error) {
	raw, ok := args[shopper.ExtraArg]
	if !ok || raw == nil {
		return nil, nil
	}
	details, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("wholesale: %s is an object of the values of the fields the store declares", shopper.ExtraArg)
	}
	return details, nil
}

// checkDetails holds the details a post carries to the store's declaration
// again, since any caller who reaches the builtin can send its own: every key
// is a field the store declares, a numeric field's value is a whole number
// within its bounds, and every other value is text. Whether a field is
// required, in its enum, within its length or of its format is the surface's
// to judge, and it did. A refusal names the field, never the value.
func checkDetails(decl []fields.Field, details map[string]any) error {
	declared := make(map[string]fields.Field, len(decl))
	for _, f := range decl {
		declared[f.Name] = f
	}
	for _, name := range slices.Sorted(maps.Keys(details)) {
		f, ok := declared[name]
		if !ok {
			return fmt.Errorf("wholesale: the store declares no field %q", name)
		}
		if f.Numeric {
			n, whole := fields.Whole(details[name])
			if !whole || f.Minimum != nil && n < *f.Minimum || f.Maximum != nil && n > *f.Maximum {
				return fmt.Errorf("wholesale: %s is a whole number%s", name, boundsOf(f))
			}
			continue
		}
		if _, text := details[name].(string); !text {
			return fmt.Errorf("wholesale: %s is text", name)
		}
	}
	return nil
}

// boundsOf says a numeric field's bounds, for a refusal.
func boundsOf(f fields.Field) string {
	if f.Minimum == nil || f.Maximum == nil {
		return ""
	}
	return fmt.Sprintf(" from %d to %d", *f.Minimum, *f.Maximum)
}

// sealDetails splits checked details by the declaration. A sealed field's
// value is kept as ciphertext under the instance's master key, trimmed as the
// key seals it, with the fingerprint it is listed by; every other value is
// kept as it came. A sealed value is in no other map, and no error names it.
// A blank value is no value.
func sealDetails(decl []fields.Field, details map[string]any) (plain, sealed, fingerprints map[string]any, err error) {
	sealedField := map[string]bool{}
	for _, f := range decl {
		if f.Sealed {
			sealedField[f.Name] = true
		}
	}
	plain, sealed, fingerprints = map[string]any{}, map[string]any{}, map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(details)) {
		value := details[name]
		if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
			continue
		}
		if !sealedField[name] {
			plain[name] = value
			continue
		}
		text, _ := value.(string)
		text = strings.TrimSpace(text)
		cipher, _, err := secret.Encrypt(text)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("wholesale: the field %q could not be sealed: %w", name, err)
		}
		sealed[name] = cipher
		fingerprints[name] = listedFingerprint(text)
	}
	return plain, sealed, fingerprints, nil
}

// listedFingerprint is what a listing shows of a sealed value: "..." and its
// last four characters when it has eight or more, else "..." alone, so a
// short value is never shown half.
func listedFingerprint(value string) string {
	runes := []rune(value)
	if len(runes) < 8 {
		return "..."
	}
	return "..." + string(runes[len(runes)-4:])
}
