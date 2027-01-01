package contract

// Restart is what counts on Windows as one: shut down, it keeps running below, and
// goes on where it was when it is switched on again.
const Restart = "Choose Restart for that, as Shut down is not enough."

// Because is the sentence for a reason: why a machine of this system cannot run
// models, or be a workbench, or what it waits for. The command on the machine and
// the Fleet page say the same.
func Because(system, why string, models bool) string {
	switch why {
	case WhyChip:
		if system == Mac {
			return "Models need a Mac with Apple Silicon."
		}
		return "Models need a computer with an Intel or AMD processor."
	case WhySystem:
		switch {
		case system == Mac && models:
			return "Models need macOS 14 or later."
		case system == Mac:
			return "Docker Desktop needs macOS 15 or later."
		case models:
			return "Models need Windows 11, or Windows 10 22H2."
		}
		return "Docker Desktop needs Windows 11 23H2 or later, or Windows 10 22H2, and does not run on a Windows Server."
	case WhyMemory:
		switch {
		case models && system == Mac:
			return "Models need a Mac with 16 GB of memory."
		case !models && system == Linux:
			return "A workbench needs 4 GB of memory."
		case models:
			return "Models need 8 GB of memory, beside what the graphics card has."
		}
		return "A workbench needs 8 GB of memory."
	case WhyCard:
		return "Models need a graphics card from NVIDIA or AMD that has 8 GB of memory of its own."
	case WhyCardMemory:
		return "The graphics card has too little memory. Models need one with 8 GB."
	case WhyDriver:
		return "The driver of the graphics card is missing or too old. Install the newest one from the maker of the card, and run the command again."
	case WhyVirtual:
		return "Virtualization is switched off in the settings that the computer starts with, its BIOS or UEFI. Switch it on there, and run the command again."
	case WhySystemd:
		return "This Linux runs without systemd, which MemQL Cockpit needs."
	case WhyLimits:
		return "This Linux does not keep a container to its share of the memory, which a workbench needs. That takes version 2 of its control groups, with memory and pids."

	case WhyDisk:
		return "There is too little free space on the disk. It goes on by itself once there is room."
	case WhyOffline:
		return "The download does not get through. It goes on by itself once the connection is back."
	case WhyMissing:
		return "There is no Docker yet that it may use. Run the command again, and it helps with that."
	case WhyStopped:
		what, how, more := "Docker", "Open", ""
		if system == Linux {
			how = "Start"
		}
		if models {
			what, more = "Ollama", " Or run the command again, and MemQL gets one of its own."
		}
		return what + " is not running. " + how + " it, and the rest follows by itself." + more
	case WhyRestart:
		if system == Windows {
			return "The computer has to restart once. " + Restart + " The rest follows by itself."
		}
		return "The computer has to restart once. The rest follows by itself."
	case WhyRoom:
		return "Docker has less than 2 processors or 2 GB of memory. Give it more in its settings, under Resources."
	case WhyDockerOther:
		return "Docker runs Windows containers. Switch it to Linux containers in its menu."
	case WhyPower:
		return "It is on battery. Plug it in, and it goes on by itself."
	case WhyCardClosed:
		return "The graphics card is not open to your programs yet. Run the command again, and give the administrator's password when it asks for it."
	case WhyBusy:
		return "Other programs use its memory right now. It works again once enough is free."
	case WhyProgram:
		return "It needs an update before it can run anything."
	case WhyTight:
		return "Other programs use much of its memory right now, so its larger models wait until enough of it is free."
	}
	return ""
}

// CommandHelps is whether running the command again is what helps with a reason, as its
// sentence says. The Fleet page offers it there.
func CommandHelps(why string, models bool) bool {
	switch why {
	case WhyDriver, WhyVirtual, WhyMissing, WhyCardClosed:
		return true
	case WhyStopped:
		return models
	}
	return false
}
