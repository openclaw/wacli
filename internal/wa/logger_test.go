package wa

import (
	"bytes"
	"context"
	"errors"
	"go.mau.fi/whatsmeow"
	"strings"
	"testing"
	"time"
)

func TestWhatsmeowLoggerWritesToConfiguredWriter(t *testing.T) {
	var stderr bytes.Buffer
	logger := newWhatsmeowLogger("Client", "ERROR", &stderr)

	logger.Warnf("hidden warning")
	if stderr.Len() != 0 {
		t.Fatalf("WARN was written for ERROR logger: %q", stderr.String())
	}

	logger.Errorf("Failed to issue privacy token for %s: %v", "123@s.whatsapp.net", "bad-request")
	got := stderr.String()
	if !strings.Contains(got, "[Client ERROR] Failed to issue privacy token for 123@s.whatsapp.net: bad-request") {
		t.Fatalf("unexpected log line: %q", got)
	}
}

func TestWhatsmeowLoggerSubmoduleSharesWriter(t *testing.T) {
	var stderr bytes.Buffer
	logger := newWhatsmeowLogger("Client", "ERROR", &stderr)

	logger.Sub("Socket").Errorf("boom")
	got := stderr.String()
	if !strings.Contains(got, "[Client/Socket ERROR] boom") {
		t.Fatalf("unexpected submodule log line: %q", got)
	}
}

func TestPhonePairingFailureSignal(t *testing.T) {
	c := &Client{pairCodeFailure: make(chan struct{}, 1)}
	logger := newWhatsmeowLogger("Client", "ERROR", nil)
	logger.onError = c.observePairCodeFailure
	logger.Errorf("unrelated: %s", "diagnostic")
	select {
	case <-c.pairCodeFailure:
		t.Fatal("unrelated error ended pairing")
	default:
	}
	logger.Errorf("Failed to handle code pair notification: %s", errors.New("request timed out"))
	select {
	case <-c.pairCodeFailure:
		t.Fatal("transient request error ended pairing")
	default:
	}
	logger.Errorf("Failed to handle code pair notification: %s", &whatsmeow.ElementMissingError{Tag: "link_code_pairing_wrapped_primary_ephemeral_pub"})
	logger.Errorf("Failed to handle code pair notification: %s", &whatsmeow.ElementMissingError{Tag: "link_code_pairing_wrapped_primary_ephemeral_pub"})
	select {
	case <-c.pairCodeFailure:
	default:
		t.Fatal("failed pairing did not wake the waiter")
	}
	c.pairCodeFailure = nil
	logger.Errorf("Failed to handle code pair notification: %s", &whatsmeow.ElementMissingError{Tag: "link_code_pairing_wrapped_primary_ephemeral_pub"})
}

func TestPhonePairingFailureEndsActiveWait(t *testing.T) {
	c := &Client{pairCodeFailure: make(chan struct{}, 1)}
	logger := newWhatsmeowLogger("Client", "ERROR", nil)
	logger.onError = c.observePairCodeFailure
	qr := make(chan whatsmeow.QRChannelItem, 1)
	qr <- whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "synthetic"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := waitForPairing(ctx, nil, ConnectOptions{PairPhoneNumber: "15550000001"}, qr, c.pairCodeFailure, func() (string, error) {
		logger.Errorf("Failed to handle code pair notification: %s", &whatsmeow.ElementMissingError{Tag: "link_code_pairing_wrapped_primary_ephemeral_pub"})
		return "TEST-CODE", nil
	})
	if err == nil || !strings.Contains(err.Error(), "phone pairing failed") || !strings.Contains(err.Error(), "auth --phone") {
		t.Fatalf("pairing failure = %v", err)
	}
}
