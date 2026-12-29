package pipelines

// by_place.go -- what the apps of repositories do otherwise where a person's place and what is
// ticked for them decide (discovery.ByPlace). There one permission is for everything about every
// repository of an organization, whoever added it. What a repository's record says of its adder
// counts for nothing but whose the notices of its pipeline are.

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// connects is the permission to connect a repository.
const connects = "pipelines/connect"

func byPlace() bool { return !discovery.NeedsDataRight() }

// mayConnect refuses whoever may not connect repositories in this account.
func (s *Sources) mayConnect(ctx context.Context, account string) error {
	if account == "" || !discovery.Permitted(ctx, discovery.Asks(s.capable), account, connects) {
		return discovery.NotPermitted(connects)
	}
	return nil
}

// asInstanceByPlace is the instance's own context where places decide. The rule of a repository's
// record, and of its builds, keeps them for others than whoever has the permission. Whoever uses
// this asks for that before anything is written or told. Elsewhere the caller goes on as they are.
//
// The caller's own context stays the one for what is theirs: their session, their connection, and
// their access to a repository of the platform.
func asInstanceByPlace(ctx context.Context) (context.Context, error) {
	if !byPlace() {
		return ctx, nil
	}
	return discovery.InstanceFor(ctx, "system:pipelines:repositories")
}

// roleByPlace is the role of somebody's place, and empty for whoever has none: they are gone,
// suspended or not active. No role that is stored for them says anything but who the Owner is.
func (s *Sources) roleByPlace(ctx context.Context, person string) (auth.Role, error) {
	e, ok := s.engine.(auth.StandingSource)
	if !ok {
		return "", errors.New("nobody's place can be read here")
	}
	server, err := asPipeline(ctx)
	if err != nil {
		return "", err
	}
	reading, failures := auth.ContextWithReadFailures(memql.ContextWithFreshRead(server))
	standing, err := e.StandingOf(reading, person)
	if err = cmp.Or(err, failures.Err()); err != nil {
		return "", err
	}
	return standing.Place.Role(), nil
}

// connectors is everybody who may connect repositories now, the Owner among them, and has an
// address.
func (s *Sources) connectors(ctx context.Context) ([]map[string]any, error) {
	e, ok := s.engine.(interface {
		HoldersOf(ctx context.Context, app, permission string) ([]string, error)
	})
	if !ok {
		return nil, errors.New("who may connect repositories cannot be read here")
	}
	server, err := asPipeline(ctx)
	if err != nil {
		return nil, err
	}
	reading, failures := auth.ContextWithReadFailures(server)
	unread := func(err error) error { return fmt.Errorf("who may connect repositories cannot be read now: %w", err) }
	holders, err := e.HoldersOf(reading, "pipelines", "connect")
	if err != nil {
		return nil, unread(err)
	}
	var people []map[string]any
	for _, id := range holders {
		rows, err := s.query(reading, "userByIdSystem", map[string]any{"userId": canonical(userConcept, id)})
		if err = cmp.Or(err, failures.Err()); err != nil {
			return nil, unread(err)
		}
		if len(rows) == 1 && same(value(rows[0], "id"), id) && noticeAddress(value(rows[0], "primaryEmail")) {
			people = append(people, rows[0])
		}
	}
	return people, nil
}

// setAutoDeployByPlace turns the automatic builds of a repository on or off for whoever may
// connect repositories. The builds go on when nobody is there, so a badge at a shared terminal and
// a program that runs for a person turn them off, and never on. Of a repository of the platform
// GitHub is asked as well, about whoever does it.
func (s *Sources) setAutoDeployByPlace(ctx context.Context, args map[string]any) error {
	ac, ok := auth.AccessFromContext(ctx)
	on, said := args["autoDeploy"].(bool)
	if !ok || ac.UserId == "" || ac.Synthetic || !said {
		return memql.ErrCapabilityNotHeld
	}
	acting, err := asInstanceByPlace(ctx)
	if err != nil {
		return err
	}
	id := value(args, "packageId")
	rows, err := s.query(acting, "packageById", map[string]any{"packageId": canonical(packageConcept, id)})
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		return discovery.NotPermitted(connects)
	}
	if err := s.mayConnect(ctx, value(rows[0], "accountId")); err != nil {
		return err
	}
	if on {
		if err := auth.MayChangeAuthority(ctx); err != nil {
			return err
		}
	}
	if err := authorizePlatformSource(ctx, s.engine, s.client, rows[0]); err != nil {
		return err
	}
	checked, err := sourceFence(auth.ContextWithInternalOrigin(acting), rows[0])
	if err != nil {
		return err
	}
	return s.write(checked, "setPackageAutoDeploy", map[string]any{"packageId": value(rows[0], "id"), "autoDeploy": on})
}
