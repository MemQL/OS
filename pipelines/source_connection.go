package pipelines

// source_connection.go -- the GitHub connection that a source is read with. It stays its person's,
// because a token for GitHub is theirs. It is used for this source and nothing else, whoever builds
// the source, and only while its person has a role on the technical side. When that ends, or GitHub
// no longer takes it, the websites stay as they are, the source says so (package.connectionEnded),
// and those who can connect it again are told (ended_notice.go).

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/MemQL/Engine/component/auth"
)

const userConcept = "v1:identity:user"

// ReadBy is the person whose GitHub connection a source is read with: whoever added it, unless
// somebody else has connected it since.
func ReadBy(source map[string]any) string {
	return cmp.Or(value(source, "connectedBy"), value(source, "ownerUserId"))
}

// Why a connection has ended, as its source says it.
const (
	EndedPerson  = "person"  // its person has no role on the technical side any more
	EndedRevoked = "revoked" // it was taken back, or it is not there
	EndedRefused = "refused" // GitHub does not let it see the repository any more, or write to one of the platform
)

// endedConnection is an error that lasts: the source needs another connection. What could not be read
// or asked is never one, and neither is what has another cause, such as a branch that is gone.
type endedConnection struct {
	why   string
	known bool // an earlier check found it so
	error
}

func (e endedConnection) Unwrap() error { return e.error }

// turnedAway is err, and says that a connection has ended when GitHub answered that whoever asked may
// not see this repository.
func turnedAway(err error) error {
	if answer, ok := errors.AsType[notServed](err); ok {
		switch answer.status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			return endedConnection{why: EndedRefused, error: err}
		}
	}
	return err
}

// connectionStands is whether a source may be read with its connection now, by the rights that the
// connection's person has today. It asks nothing of GitHub, which has the last word.
func (s *Sources) connectionStands(ctx context.Context, source map[string]any) error {
	if value(source, "credentialId") == "" {
		return nil
	}
	holds, err := s.asPerson(ctx, ReadBy(source), func(ctx context.Context) (bool, error) {
		return s.capable(ctx, value(source, "accountId"), "execute", "app:pipelines/repositories"), nil
	})
	if err != nil {
		return fmt.Errorf("it cannot be read now whether the connection of this source may be used: %w", err)
	}
	if !holds {
		return endedConnection{why: EndedPerson, error: errors.New("credential_not_found")}
	}
	return nil
}

// noteEnded writes on a source that its connection has ended, why, and when the check that found it so
// began. The first check does that, and a later one says that it is known. It answers with err, whatever
// that is about.
func (s *Sources) noteEnded(ctx context.Context, source map[string]any, err error, checked time.Time) error {
	over, ok := errors.AsType[endedConnection](err)
	if !ok {
		return err
	}
	if value(source, "connectionEnded") != "" {
		over.known = true
		return over
	}
	fenced, unfenced := sourceFence(auth.ContextWithInternalOrigin(ctx), source)
	if unfenced != nil {
		return errors.Join(err, unfenced)
	}
	return errors.Join(err, s.write(fenced, "recordSourceConnectionEnded", map[string]any{
		"packageId": value(source, "id"), "connectionEnded": over.why, "connectionEndedAt": checked.UTC().Format(time.RFC3339Nano)}))
}
