package main

import "testing"

func TestLocalModelsOnly(t *testing.T) {
	for _, s := range []string{"", "m:cloud", "m:9b-cloud", "host/other", "m:9b-remote", "model:latest", "m:9b?url=elsewhere"} {
		if localModel(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"m:9b", "small:4b-q4_K_M"} {
		if !localModel(s) {
			t.Fatal(s)
		}
	}
}
