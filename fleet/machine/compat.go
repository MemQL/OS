package machine

import "github.com/MemQL/OS/fleet/machine/host"

// Spare is the original worker's memory reserve.
const Spare = host.Spare

// Explain describes a Mac worker state for clients using the original API.
func Explain(state, site string) string {
	return (Words{Site: site, Here: "this Mac"}).Explain(state)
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
		return "This Mac cannot work for a fleet. Nothing was added."
	}
	if message := (Words{Site: site, Here: "a Mac"}).Known(err); message != "" {
		return message
	}
	return site + " answered something else than expected. Run the command again later, or ask whoever runs it. Nothing was added."
}
