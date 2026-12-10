package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"
)

type healthFake struct {
	calls int
	err   error
}

func (f *healthFake) ProbeTransport(ctx context.Context) (uint64, error) { f.calls++; return 3, f.err }

func TestSyncHealthValidatesAndBypassesSendQueue(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(time.Second))
	fake := &healthFake{}
	go handleSendDelegateConn(context.Background(), server, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		return executeSyncHealth(ctx, fake, req), nil
	}, make(chan struct{}, 1), newSendPacer(sendSpacing{}))
	nonce := "00112233445566778899aabbccddeeff"
	req := sendDelegateRequest{Version: 1, Kind: syncHealthKind, HealthVersion: 1, HealthNonce: nonce, TimeoutMS: 500}
	if err := json.NewEncoder(client).Encode(req); err != nil {
		t.Fatal(err)
	}
	var resp sendDelegateResponse
	if err := json.NewDecoder(client).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || fake.calls != 1 || validateSyncHealthResponse(resp, nonce) != nil {
		t.Fatalf("%+v calls=%d", resp, fake.calls)
	}
	for _, bad := range []*syncHealthResult{nil, {Version: 2, Nonce: nonce, Generation: 3, Scope: "transport"}, {Version: 1, Nonce: "wrong", Generation: 3, Scope: "transport"}, {Version: 1, Nonce: nonce, Scope: "transport"}} {
		if validateSyncHealthResponse(sendDelegateResponse{OK: true, Health: bad}, nonce) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestSyncHealthRejectsInvalidRequestAndFailure(t *testing.T) {
	f := &healthFake{}
	if resp := executeSyncHealth(context.Background(), f, sendDelegateRequest{HealthVersion: 1, HealthNonce: "bad"}); resp.OK || f.calls != 0 {
		t.Fatalf("%+v calls=%d", resp, f.calls)
	}
	f.err = errors.New("closed stream")
	if resp := executeSyncHealth(context.Background(), f, sendDelegateRequest{HealthVersion: 1, HealthNonce: "00112233445566778899aabbccddeeff"}); resp.OK || resp.Health != nil {
		t.Fatalf("%+v", resp)
	}
}
