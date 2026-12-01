package main

import (
	"regexp"
	"strings"
	"testing"
)

func TestDisplayVersionNamesForkAndUpstream(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(forkVersion) {
		t.Fatalf("forkVersion %q is not semver", forkVersion)
	}
	got := displayVersion()
	if !strings.HasPrefix(got, "better-wa-cli "+forkVersion+" ") || !strings.Contains(got, "(wacli "+effectiveVersion()+")") {
		t.Fatalf("displayVersion() = %q", got)
	}
}
