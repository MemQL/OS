package deployables

import (
	"fmt"
	"strings"
	"testing"
)

func TestInvitationProgressReadOnly(t *testing.T) {
	v := &operationPage{}
	v.invitationProgress(20, 4, 3, 1)
	for _, text := range []string{"20 sent", "4 skipped", "3 awaiting confirmation", "1 failed"} {
		if !strings.Contains(fmt.Sprint(v.Facts), text) {
			t.Fatal("missing receipt count", text)
		}
	}
	if len(v.Records)+len(v.changes)+len(v.Links) != 0 {
		t.Fatal("receipts must never trigger delivery")
	}
}
