package deployables

import (
	"fmt"
	"github.com/MemQL/OS/pipelines"
)

func (v *operationPage) pipelineNotifications(site map[string]any, r pipelines.NotificationReview, err error) {
	mode := map[string]string{"off": "Off", "issues": "Failures and pending cleanup", "all": "All outcomes and pending cleanup"}[r.Mode]
	if err != nil || mode == "" || r.Fence == "" {
		v.fact("Pipeline notifications", "Inbox unavailable. Reopen tracking to try again.")
		return
	}
	v.fact("Pipeline notifications", mode)
	for _, n := range r.Inbox {
		if n.Version == 0 || n.Label() == "" {
			continue
		}
		status := "Read"
		if n.Unread {
			status = "Unread"
		}
		note := fmt.Sprintf("%s · Attempt %d · Steps completed %d of %d", n.Occurred.UTC().Format("02 Jan 2006 15:04 UTC"), n.Attempt, n.Completed, n.Steps)
		if len(n.Revision) == 40 {
			note += " · " + n.Revision[:12]
		}
		v.fact(status+" · "+n.Label(), note)
	}
	action := func(op, label, effect string) {
		if r.Allows(op) {
			v.change(site, op, label, effect, "", map[string]any{"notifications": r})
		}
	}
	action("notifyRead", "Mark shown notices as read", "Acknowledge the unread pipeline notices displayed here. Other notices stay unread.")
	action("notifyAll", "All pipeline outcomes", "Receive successes, failures, cancellations and pending cleanup for this repository in your inbox and any selected channels.")
	action("notifyIssues", "Pipeline issues only", "Receive failures and pending cleanup for this repository in your inbox and any selected channels.")
	action("notifyOff", "Turn notifications off", "Stop new notices and turn off external channels for this repository. Keep earlier inbox items.")
	for _, channel := range []string{"Email", "Discord"} {
		if r.Allows("notifyStop" + channel) {
			status := "Selected"
			if !r.ChannelReady(channel) {
				status = "Paused. Turn off and select again when your approved destination is available."
			}
			v.fact(channel+" notifications", status)
		}
		action("notify"+channel, "Enable "+channel+" notifications", "Send future pipeline status updates to your operator-approved "+channel+" destination for this repository. Commands and logs stay private.")
		action("notifyStop"+channel, "Stop "+channel+" notifications", "Stop future "+channel+" notifications for this repository. Keep inbox notifications on.")
	}
}
