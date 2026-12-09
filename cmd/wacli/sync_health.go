package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
	"os"
	"time"
)

const syncHealthKind = "sync_health"
const syncHealthVersion = 1

type syncHealthResult struct {
	Version    int    `json:"version"`
	Nonce      string `json:"nonce"`
	Generation uint64 `json:"connection_generation"`
	Scope      string `json:"scope"`
}
type syncHealthClient interface {
	ProbeTransport(context.Context) (uint64, error)
}

func executeSyncHealth(ctx context.Context, client syncHealthClient, req sendDelegateRequest) sendDelegateResponse {
	nonce, err := hex.DecodeString(req.HealthNonce)
	if req.HealthVersion != syncHealthVersion || err != nil || len(nonce) != 16 {
		return sendDelegateResponse{Error: "invalid sync health request"}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	generation, err := client.ProbeTransport(ctx)
	if err != nil {
		return sendDelegateResponse{Error: "sync transport health failed: " + err.Error()}
	}
	if generation == 0 {
		return sendDelegateResponse{Error: "sync transport health returned no connection generation"}
	}
	return sendDelegateResponse{OK: true, Health: &syncHealthResult{Version: syncHealthVersion, Nonce: req.HealthNonce, Generation: generation, Scope: "transport"}}
}

func validateSyncHealthResponse(resp sendDelegateResponse, nonce string) error {
	if resp.Health == nil || resp.Health.Version != syncHealthVersion || resp.Health.Nonce != nonce || resp.Health.Generation == 0 || resp.Health.Scope != "transport" {
		return fmt.Errorf("invalid sync health reply; upgrade and restart the running sync process")
	}
	return nil
}

func newSyncHealthCmd(flags *rootFlags) *cobra.Command {
	return &cobra.Command{Use: "health", Short: "Probe the running sync's transport without opening a session", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(context.Background(), min(commandTimeout(flags), 5*time.Second))
		defer cancel()
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return err
		}
		nonce := hex.EncodeToString(random[:])
		resp, err := delegateSend(ctx, flags, sendDelegateRequest{Kind: syncHealthKind, HealthVersion: syncHealthVersion, HealthNonce: nonce})
		if err != nil {
			return fmt.Errorf("sync health requires a running, responsive sync --follow: %w", err)
		}
		if err := validateSyncHealthResponse(resp, nonce); err != nil {
			return err
		}
		if flags.asJSON {
			return out.WriteJSON(os.Stdout, resp.Health)
		}
		fmt.Fprintf(os.Stdout, "Transport healthy (connection generation %d); archive completeness is not checked.\n", resp.Health.Generation)
		return nil
	}}
}
