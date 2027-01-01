package contract

import (
	"slices"
)

// The systems a machine may have.
const (
	Mac     = "mac"
	Windows = "windows"
	Linux   = "linux"
)

// Systems are in the order in which a person is asked for theirs.
var Systems = []string{Mac, Windows, Linux}

// How one of a machine's abilities stands.
const (
	Ready    = "ready"
	Getting  = "getting"  // it is being installed or downloaded
	Waiting  = "waiting"  // for the person, or for something that Why names
	Trouble  = "trouble"  // Reference leads to what went wrong
	Unable   = "unable"   // the machine cannot, and Why says why
	Declined = "declined" // the person did not want it
)

// Why a machine cannot, or what it waits for.
const (
	WhyChip       = "chip"        // a Mac without Apple Silicon, or a Windows on ARM
	WhySystem     = "system"      // the system is too old, or a server's
	WhyMemory     = "memory"      // too little memory
	WhyCard       = "card"        // no graphics card that can run models
	WhyCardMemory = "card_memory" // the graphics card has too little memory
	WhyDriver     = "driver"      // the graphics card's driver is missing or too old
	WhyVirtual    = "virtual"     // virtualization is switched off in the firmware
	WhySystemd    = "systemd"     // a Linux without it
	WhyLimits     = "limits"      // a Linux that keeps no container to its share

	WhyDisk        = "disk"         // too little free space
	WhyOffline     = "offline"      // the download does not get through
	WhyMissing     = "missing"      // Docker is not installed
	WhyStopped     = "stopped"      // Docker is installed, and does not run, or their Ollama
	WhyRestart     = "restart"      // the machine has to restart first
	WhyRoom        = "room"         // Docker has too little memory or processors
	WhyDockerOther = "docker_other" // Docker runs another kind of containers
	WhyPower       = "power"        // it is on battery
	WhyBusy        = "busy"         // other programs use its memory
	WhyCardClosed  = "card_closed"  // Linux: the graphics card is not open to their programs

	WhyProgram = "program" // its MemQL Cockpit is too old for jobs, which the instance finds out

	WhyTight = "tight" // it runs models, and larger ones wait, as other programs use its memory
)

var (
	cannot = []string{WhyChip, WhySystem, WhyMemory, WhyCard, WhyCardMemory, WhyDriver, WhyVirtual, WhySystemd, WhyLimits}
	waits  = []string{WhyDisk, WhyOffline, WhyMissing, WhyStopped, WhyRestart, WhyRoom, WhyDockerOther, WhyPower, WhyBusy, WhyCardClosed}
)

// Ability is what a machine says that it can do for its fleet. It is in fixed
// words and numbers, so that nothing a machine writes reaches a person.
type Ability struct {
	System     string      `json:"system"`
	Models     Part        `json:"models"`
	Workbench  Part        `json:"workbench"`
	Extensions []Extension `json:"extensions,omitempty"`
}

// Part is how one ability stands. Percent says how far getting ready is. The
// instance made the Reference when the machine told it of the trouble, and gets it
// back here.
type Part struct {
	State     string `json:"state"`
	Why       string `json:"why,omitempty"`
	Percent   int    `json:"percent,omitempty"`
	Reference string `json:"reference,omitempty"`
}

// Tight is how models stand while some of them work and larger ones wait for memory.
var Tight = Part{State: Ready, Why: WhyTight}

// Able is whether the machine has the ability, or will have it once it is ready.
func (p Part) Able() bool { return p.State != Unable && p.State != Declined && p.State != "" }

// Getting is whether the machine is getting something ready, so that what it says
// will soon be old.
func (a Ability) Getting() bool { return a.Models.State == Getting || a.Workbench.State == Getting }

// Plain is whether everything in it is one of the words above.
func (a Ability) Plain() bool {
	return slices.Contains(Systems, a.System) && (a.Models.plain() || a.Models == Tight) && a.Workbench.plain() && plainExtensions(a.Extensions)
}
func (p Part) plain() bool {
	switch {
	case p.Percent < 0 || p.Percent > 100 || p.Percent != 0 && p.State != Getting:
		return false
	case p.Reference != "" && (p.State != Trouble || !IsReference(p.Reference)):
		return false
	}
	switch p.State {
	case Ready, Getting, Declined, Trouble:
		return p.Why == ""
	case Waiting:
		return slices.Contains(waits, p.Why)
	case Unable:
		return slices.Contains(cannot, p.Why)
	}
	return false
}

// The sizes of work, from the smallest.
const (
	Small  = "small"
	Medium = "medium"
	Large  = "large"
)

// Model is one that machines get by themselves. An account that has chosen none
// has its work done by these, so a new machine is of use at once. Memory is what
// a Mac needs for it, and Card the memory of a graphics card, in GB.
type Model struct {
	Size, Name   string
	Bytes        uint64
	Memory, Card int
}

// Models have passed our own measurements, or are the next size up of one that
// has. Their names say exactly which build of a model it is.
var Models = []Model{
	{Size: Small, Name: "qwen3.5:4b-q4_K_M", Bytes: 3_320_000_000, Memory: 16, Card: 8},
	{Size: Medium, Name: "qwen3.5:9b-q4_K_M", Bytes: 6_550_000_000, Memory: 24, Card: 12},
	{Size: Large, Name: "qwen3.8:27b-q4_K_M", Bytes: 17_740_000_000, Memory: 48, Card: 24},
}
