package machine

import (
	"errors"
	"strings"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// Words are the sentences for the person whose machine this is. Site is the
// instance, as in os.example.org, and Here the machine: "this Mac" or "this
// computer".
type Words struct{ Site, Here string }

// Explain is what a machine says of itself (Run's state).
func (w Words) Explain(state string) string {
	if reference, ok := strings.CutPrefix(state, Failing); ok {
		return "Connected, but no model answers as it should on " + w.Here + ". " + Refer(reference)
	}
	switch state {
	case Offering:
		return "Connected, and waiting for work."
	case Tight:
		return "Connected, and waiting for work. Other programs use much of the memory right now, so the larger models wait until enough of it is free."
	case "working":
		return "Connected, and working."
	case InTouch:
		return "Connected."
	case Without:
		return "Connected, without a model that can be used for this."
	case NoModel:
		return "Connected, but without a model that passed its test. To get one: ollama pull " + Recommended
	case errPlatform.Error():
		return "Looking at " + w.Here + ". That takes a moment."
	case errRuntime.Error():
		return "Waiting for Ollama."
	case errPower.Error():
		return "Waiting until " + w.Here + " is plugged in."
	case errProtocol.Error():
		return w.Site + " answered something else than expected. Trying again."
	case ErrMemory.Error():
		return "Waiting for free memory."
	case ErrRefused.Error():
		return w.Site + " turns " + w.Here + " away. It is paused or removed there, or your role changed."
	case ErrPaused.Error():
		return "Paused on the Fleet page of " + w.Site + ". It goes on as soon as somebody presses Resume there."
	case ErrGone.Error():
		return w.Site + " has removed " + w.Here + " from its fleet. To add it again, press Add machine on the Fleet page and run the command again. What was downloaded is still here."
	case ErrOffline.Error():
		return "Waiting for " + w.Site + ", which does not answer."
	case errUpgrade.Error():
		return w.Site + " needs a newer MemQL Cockpit. Run the command from the Fleet page again."
	case "":
		return "Starting."
	}
	return "Trying again: " + state + "."
}

// Apart is a state without what is about its models alone, and that, as contract has
// it. A person reads the one with the connection, and the other with the models.
// contract.Getting means that they are being tested, or that their Ollama starts.
func Apart(state string) (connection string, models contract.Part) {
	if reference, ok := strings.CutPrefix(state, Failing); ok {
		return InTouch, contract.Part{State: contract.Trouble, Reference: reference}
	}
	switch state {
	case InTouch:
		return InTouch, contract.Part{State: contract.Getting}
	case Without:
		return InTouch, contract.Part{State: contract.Declined}
	case errPower.Error():
		return InTouch, contract.Part{State: contract.Waiting, Why: contract.WhyPower}
	case ErrMemory.Error():
		return InTouch, contract.Part{State: contract.Waiting, Why: contract.WhyBusy}
	case Tight:
		return Offering, contract.Part{State: contract.Ready, Why: contract.WhyTight}
	}
	return state, contract.Part{}
}

// Refer says what to do about trouble that nobody expected. Without a reference no
// instance has heard of it yet.
func Refer(reference string) string {
	if reference == "" {
		return "MemQL hears of it as soon as it can be reached."
	}
	return "If it stays so, contact an administrator with this reference: " + reference
}

// Known is what keeps a person from adding this machine that they can do something
// about, or whoever runs the instance. It is "" for everything else. It has ended
// when they read it, and nothing here says that it waits.
func (w Words) Known(err error) string {
	switch {
	case err == ErrNotHere:
		return "Adding a machine is not switched on at " + w.Site + ". Ask whoever runs it to switch it on. Nothing was added."
	case err == errTooOld:
		return w.Site + " cannot add " + w.Here + " this way yet. Ask whoever runs it to update it. Nothing was added."
	case errors.Is(err, ErrBusy):
		return "Too many machines are asking right now. Wait a minute and run the command again. Nothing was added."
	case errors.Is(err, ErrOffline):
		return w.Site + " does not answer. Check your connection and run the command again. Nothing was added."
	}
	return ""
}
