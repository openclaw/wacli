package main

import (
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/onboard"
	"github.com/openclaw/wacli/internal/wa"
)

func TestOnboardHistoryLimits(t *testing.T) {
	for _, tc := range []struct {
		choice string
		want   wa.HistorySyncLimits
		idle   time.Duration
	}{
		{onboard.HistoryRecent, wa.HistorySyncLimits{}, 30 * time.Second},
		{onboard.History1Year, wa.HistorySyncLimits{Full: true, Days: 365, SizeMB: 2048}, 3 * time.Minute},
		{onboard.History3Years, wa.HistorySyncLimits{Full: true, Days: 1095, SizeMB: 2048}, 3 * time.Minute},
	} {
		got, idle := onboardHistory(tc.choice)
		if got != tc.want || idle != tc.idle {
			t.Errorf("%s: got %+v %s, want %+v %s", tc.choice, got, idle, tc.want, tc.idle)
		}
	}
}

func TestOnboardRefusesUnknownHistory(t *testing.T) {
	flags := &rootFlags{}
	cmd := newOnboardCmd(flags)
	cmd.SetArgs([]string{"--history", "all", "--no-open"})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("onboard accepted --history all")
	}
	if ce := classifyError(err); ce.Code != "usage" {
		t.Fatalf("error code %q for %v", ce.Code, err)
	}
}
