package main

import (
	"encoding/binary"
	"errors"
)

// windowless changes a program for Windows so that no window opens when Windows
// starts it at login. It is one number in the head of the file, which says whether
// a program is made for a window of text.
func windowless(program []byte) error {
	const text, none = 3, 2
	wrong := errors.New("this program does not look as a program of Windows does")
	if len(program) < 0x40 {
		return wrong
	}
	at := int(binary.LittleEndian.Uint32(program[0x3c:]))
	kind := at + 24 + 68 // behind the signature, the file's head and most of the program's
	if at < 0x40 || at > 4096 || kind+2 > len(program) || string(program[at:at+4]) != "PE\x00\x00" || binary.LittleEndian.Uint16(program[kind:]) != text {
		return wrong
	}
	binary.LittleEndian.PutUint16(program[kind:], none)
	return nil
}
