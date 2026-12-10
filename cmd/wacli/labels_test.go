package main

import (
	"strings"
	"testing"
)

func TestLabelsCommandsAreOffline(t *testing.T) {
	cmd := newLabelsCmd(&rootFlags{})
	for _, name := range []string{"list", "show"} {
		sub, _, err := cmd.Find([]string{name})
		if err != nil || sub == cmd {
			t.Fatalf("missing %s", name)
		}
		if !strings.Contains(sub.Short, "observed") && !strings.Contains(sub.Short, "observed,") {
			t.Fatal(sub.Short)
		}
	}
}
