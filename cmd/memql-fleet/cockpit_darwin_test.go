//go:build arm64 && cgo

package main

import (
	"github.com/MemQL/OS/fleet/machine"
	"testing"
)

func TestCockpitOnlyOwnsOneModel(t *testing.T) {
	s := config{Settings: machine.Settings{Instance: "https://os.example.org", ID: "abcdefghijklmnopqrstuvwx", Models: []machine.Model{{Name: machine.Recommended}}}}
	if !cockpitSettings(s) {
		t.Fatal("private profile rejected")
	}
	for _, bad := range []func(*config){
		func(c *config) { c.Login = true }, func(c *config) { c.FileKey = true },
		func(c *config) { c.Models = nil }, func(c *config) { c.Models = []machine.Model{{Name: "different"}} },
		func(c *config) { c.Models = append(c.Models, c.Models[0]) }, func(c *config) { c.ID = "" }, func(c *config) { c.Instance = "http://os.example.org" },
	} {
		c := s
		bad(&c)
		if cockpitSettings(c) {
			t.Fatal("unexpected profile accepted")
		}
	}
}
func TestCockpitRequiresLocalOnly(t *testing.T) {
	for input, want := range map[string]bool{`{}`: false, `{"cloud":{"disabled":false}}`: false, `{"cloud":{"disabled":true}}`: true, `{"cloud":{"disabled":"true"}}`: false} {
		if cloudOff([]byte(input)) != want {
			t.Fatal("incorrect runtime gate")
		}
	}
}
