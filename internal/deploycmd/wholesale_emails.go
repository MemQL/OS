package deploycmd

// wholesale_emails.go -- what a store's applicants and buyers are written with,
// and having one email sent again. The words are templates of the store's
// organization (email-apply); the instance judges each before it is chosen.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ApplicantEmails are the emails a store may write to its applicants and buyers,
// in the order they come.
var ApplicantEmails = []string{"terms", "approved", "rejected", "revoked"}

const (
	applicantEmailType = "v1:wholesale:applicantEmail:"
	noneWord           = "none" // clears what it is given for
)

// WholesaleEmailsInput is a change of what a store's applicants are written with.
// Empty keeps what stands and "none" clears it. StoreID is for whoever is not shown the site.
type WholesaleEmailsInput struct {
	SiteID, StoreID, SenderID, Statement string
	Templates                            map[string]string // by email
}

func (in WholesaleEmailsInput) changes() bool {
	return in.SenderID != "" || in.Statement != "" || len(in.Templates) > 0
}

// WholesaleEmails shows what a store's applicants are written with, as the
// instance holds it once any change is made.
func WholesaleEmails(ctx context.Context, c Call, in WholesaleEmailsInput) (map[string]any, error) {
	at, site, err := programSite(ctx, c, in.SiteID)
	if err != nil {
		return nil, err
	}
	binding, _ := site["binding"].(map[string]any)
	store := bareStore(col(binding, "storeId"))
	switch named := bareStore(in.StoreID); {
	case site == nil && named == "":
		return nil, errors.New("you are not shown this site, so name the store it serves with --store")
	case site == nil:
		store = named
	case store == "":
		return nil, errors.New("the site serves no store")
	case named != "" && named != store:
		return nil, errors.New("the site does not serve that store")
	}
	read := func() (map[string]any, error) {
		row, err := first(ctx, c, "query wholesaleEmailsById", map[string]any{"emailsId": store})
		if err == nil && row != nil && bareStore(col(row, "storeId")) != store {
			return nil, errors.New("the emails read back are not this store's")
		}
		return row, err
	}
	row, err := read()
	if err != nil {
		return nil, err
	}
	if in.changes() {
		args := map[string]any{"accountId": at["accountId"], "siteId": at["siteId"], "storeId": store,
			"senderId": changed(in.SenderID, col(row, "senderId")), "statement": changed(in.Statement, col(row, "statement"))}
		// The instance takes the choice whole, so it is told what was read and
		// refuses when that has moved on.
		if row == nil {
			args["readAt"] = noneWord
		} else if at := col(row, "createdAt"); at != "" {
			args["readAt"] = at
		}
		stands := map[string]string{}
		for _, one := range records(row["emails"]) {
			stands[col(one, "kind")] = col(one, "templateId")
		}
		for kind, template := range in.Templates {
			if !slices.Contains(ApplicantEmails, kind) {
				return nil, errors.New("expected an email: terms, approved, rejected or revoked")
			}
			stands[kind] = changed(template, stands[kind])
		}
		if in.SenderID == noneWord {
			if len(in.Templates) > 0 {
				return nil, errors.New("--sender none writes to nobody, so it takes no template")
			}
			stands = nil
		}
		for kind, template := range stands {
			args[kind+"TemplateId"] = template
		}
		if _, err := stepTaken(ctx, c, "builtin wholesaleSetEmails", args); err != nil {
			return nil, err
		}
		if row, err = read(); err != nil {
			return nil, err
		}
	}
	emails := []map[string]any{}
	for _, one := range records(row["emails"]) {
		emails = append(emails, map[string]any{"email": col(one, "kind"), "templateId": col(one, "templateId"), "since": col(one, "since")})
	}
	return map[string]any{"siteId": at["siteId"], "storeId": store, "senderId": col(row, "senderId"), "statement": col(row, "statement"), "emails": emails}, nil
}

// stepTaken is the answer of a step that was taken. One that was not is an error that
// says why, in the instance's words.
func stepTaken(ctx context.Context, c Call, op string, args map[string]any) (map[string]any, error) {
	done, err := single(ctx, c, op, args)
	if err != nil {
		return nil, err
	}
	if done["saved"] != true {
		why := "it gave no reason"
		if issues, _ := done["issues"].([]any); len(issues) > 0 {
			why = fmt.Sprint(issues[0])
		}
		return nil, fmt.Errorf("the instance refused: %s", why)
	}
	return done, nil
}

// changed is what a named change makes of what stands.
func changed(named, stands string) string {
	switch named {
	case "":
		return stands
	case noneWord:
		return ""
	}
	return named
}

// WholesaleSend has the email an application stands for sent, or sent again. It
// goes out within minutes, so the answer says only that it was asked for.
func WholesaleSend(ctx context.Context, c Call, applicationID string) (map[string]any, error) {
	id := strings.TrimPrefix(normalizeID(applicationType, applicationID), applicationType)
	if id == "" {
		return nil, errors.New("expected an application ID")
	}
	asked, err := stepTaken(ctx, c, "builtin wholesaleSendEmail", map[string]any{"applicationId": id})
	if err != nil {
		return nil, err
	}
	if col(asked, "applicationId") != id {
		return nil, errors.New("the instance answered for another application")
	}
	return map[string]any{"applicationId": id, "email": col(asked, "email"), "attempt": asked["attempt"]}, nil
}

// applicantEmails are the emails of one application that went out or are to, each
// with what became of it.
func applicantEmails(ctx context.Context, c Call, id string) ([]map[string]any, error) {
	var ids []string
	for _, kind := range ApplicantEmails {
		ids = append(ids, applicantEmailType+id+"-"+kind)
	}
	rows, err := c(ctx, "query applicantEmailsByIds", map[string]any{"emailIds": ids})
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, kind := range ApplicantEmails {
		for _, row := range rows {
			if col(row, "kind") == kind {
				shown := shownNotice(row)
				maps.Copy(shown, map[string]any{"email": kind, "attempt": row["attempt"]})
				out = append(out, shown)
			}
		}
	}
	return out, nil
}
