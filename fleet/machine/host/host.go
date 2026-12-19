// Package host supplies the local Mac readings, login job and Keychain
// storage for the inference worker. None of these operations runs at import.
package host

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

type Info struct {
	Chip      string
	System    string
	MemoryGB  int
	FreeBytes uint64
	DiskBytes uint64
	OnBattery bool
}

var silicon = regexp.MustCompile(`^Apple [MA][1-9][0-9]*( [A-Za-z0-9]+)*$`)
var systemVersion = regexp.MustCompile(`^macOS ([1-9][0-9]*)(\.[0-9]+){0,2}$`)
var errUnsupported = errors.New("Fleet requires a native Apple Silicon build with macOS system frameworks")

// Supported checks the installation floor. Available memory and power
// are transient readings that the worker should check before every poll.
func Supported(info Info) bool {
	parts := systemVersion.FindStringSubmatch(info.System)
	if parts == nil {
		return false
	}
	major, err := strconv.Atoi(parts[1])
	return err == nil && major >= 13 && info.MemoryGB >= 16 && silicon.MatchString(info.Chip)
}

type probe struct {
	text    func(string) (string, error)
	counter func(string) (uint64, error)
	disk    func() (uint64, error)
	battery func() (bool, error)
}

// Inspect only returns hardware type and capacity. No device identifiers,
// host names, file names or user details are included.
func Inspect() (Info, error) { return inspectPlatform() }

func (p probe) inspect() (Info, error) {
	chip, err := p.text("machdep.cpu.brand_string")
	if err != nil {
		return Info{}, err
	}
	version, err := p.text("kern.osproductversion")
	if err != nil {
		return Info{}, err
	}
	total, free, err := p.memory()
	if err != nil {
		return Info{}, err
	}
	disk, err := p.disk()
	if err != nil {
		return Info{}, err
	}
	battery, err := p.battery()
	if err != nil {
		return Info{}, err
	}
	return Info{
		Chip: strings.TrimSpace(chip), System: "macOS " + strings.TrimSpace(version), MemoryGB: int(total >> 30),
		FreeBytes: free, DiskBytes: disk, OnBattery: battery,
	}, nil
}

func (p probe) memory() (uint64, uint64, error) {
	var counters [6]uint64
	for i, name := range []string{"hw.memsize", "hw.pagesize", "vm.page_free_count", "vm.page_purgeable_count", "vm.page_pageable_external_count", "kern.memorystatus_vm_pressure_level"} {
		n, err := p.counter(name)
		if err != nil {
			return 0, 0, err
		}
		counters[i] = n
	}
	total, page := counters[0], counters[1]
	if total == 0 || page == 0 {
		return 0, 0, errors.New("empty memory reading")
	}
	// Free includes speculative pages. Only reclaimable file-backed and
	// purgeable pages are counted in addition to that reading.
	var pages uint64
	for _, count := range counters[2:5] {
		if count > ^uint64(0)-pages {
			return 0, 0, errors.New("page counter overflow")
		}
		pages += count
	}
	if pages > ^uint64(0)/page {
		return 0, 0, errors.New("memory counter overflow")
	}
	// Normal and warning allow a separate reserve check. Refuse new work
	// under critical pressure or an unrecognized pressure reading.
	if counters[5] != 1 && counters[5] != 2 {
		return total, 0, nil
	}
	return total, min(total, pages*page), nil
}
