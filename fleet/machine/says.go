package machine

import "errors"

// Explain is what a machine says of itself (Run's state), in a sentence for the
// person it belongs to. site is the instance, as in os.example.org.
func Explain(state, site string) string {
	switch state {
	case "waiting for work":
		return "Connected, and waiting for work."
	case "working":
		return "Connected, and working."
	case NoModel:
		return "Connected, but without a model that passed its test. To get one: ollama pull " + Recommended
	case errRuntime.Error():
		return "Waiting for Ollama. Open it, or install it from https://ollama.com/download"
	case errPower.Error():
		return "Waiting until this Mac is plugged in."
	case errProtocol.Error():
		return site + " answered something else than expected. Trying again."
	case ErrMemory.Error():
		return "Waiting for free memory."
	case ErrRefused.Error():
		return site + " turns this Mac away. It is paused or removed there, or your role changed."
	case ErrOffline.Error():
		return "Waiting for " + site + ", which does not answer."
	case errUpgrade.Error():
		return site + " needs a newer MemQL Cockpit. Disconnect it here, and add this Mac again."
	case errPlatform.Error():
		return "This Mac cannot work for a fleet. It needs Apple Silicon, macOS 13 or later and 16 GB of memory."
	case "":
		return "Starting."
	}
	return "Trying again: " + state + "."
}

// Trouble is what keeps a person from adding this machine, or it from working at
// once. It has ended when they read it, and nothing here says that it waits.
func Trouble(err error, site string) string {
	switch {
	case err == errRuntime:
		return "Ollama stopped answering. Open it, and this Mac offers a model by itself."
	case err == errPower:
		return "This Mac is on battery, and works for the fleet only while it is plugged in."
	case err == ErrMemory:
		return "No installed model fits into the memory that is free right now. Close a few programs, and this Mac offers one by itself."
	case err == ErrTest:
		return "No installed model passed the test."
	case err == errModels:
		return "The installed models are changing right now. This Mac offers one by itself."
	case err == errPlatform:
		return Explain(err.Error(), site) + " Nothing was added."
	case err == ErrNotHere:
		return "Adding a machine is not switched on at " + site + ". Ask whoever runs it to switch it on. Nothing was added."
	case err == errTooOld:
		return site + " cannot add a Mac this way yet. Ask whoever runs it to update it. Nothing was added."
	case errors.Is(err, ErrBusy):
		return "Too many machines are asking right now. Wait a minute and run the command again. Nothing was added."
	case errors.Is(err, ErrOffline):
		return site + " does not answer. Check your connection and run the command again. Nothing was added."
	}
	return site + " answered something else than expected. Run the command again later, or ask whoever runs it. Nothing was added."
}
