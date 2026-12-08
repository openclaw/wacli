package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	appPkg "github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/config"
	"github.com/openclaw/wacli/internal/guard"
	"github.com/openclaw/wacli/internal/onboard"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/wa"
	"github.com/spf13/cobra"
)

// waLoginDriver links the device through the same sync path as `wacli auth`,
// with quiet presence so the phone keeps its notifications.
type waLoginDriver struct {
	flags  *rootFlags
	sizeMB uint32 // how much a full history sync may carry
}

func (d waLoginDriver) Login(ctx context.Context, m onboard.Method, h onboard.Hooks) (int64, error) {
	limits, idleExit := onboardHistory(m.History, d.sizeMB)
	// Pairing carries these limits, so they must be set before the handshake.
	wa.SetHistorySyncLimits(limits)
	a, lk, err := newApp(ctx, d.flags, true, true)
	if err != nil {
		return 0, err
	}
	defer closeApp(a, lk)
	var pairCode func(string)
	if m.Phone != "" {
		pairCode = h.OnPairCode
	}
	res, err := a.Sync(ctx, appPkg.SyncOptions{
		Mode:            appPkg.SyncModeBootstrap,
		PresenceMode:    appPkg.SyncPresenceModeQuiet,
		AllowQR:         true,
		OnQRCode:        h.OnQR,
		PairPhoneNumber: m.Phone,
		OnPairCode:      pairCode,
		RefreshContacts: true,
		RefreshGroups:   true,
		RefreshChannels: true,
		IdleExit:        idleExit,
		AfterConnect: func(context.Context) error {
			h.OnLinked(accountNumber(a.WA().LinkedJID()))
			return nil
		},
	})
	return res.MessagesStored, err
}

// onboardHistory turns the history choice on the page into pairing limits and
// how long the first sync may stay quiet before it ends. A full sync arrives
// in chunks the phone prepares one by one, so it gets a longer quiet spell than
// the recent window. Every full choice sets a size: without one a personal
// account was seen stopping at about 50 MB.
// onboardHistorySizeMB is the default size bound of a full sync. A history
// sync carries text and media references, not the media itself, so 10 GB is
// far more than years of chats need; it is a ceiling, not a request.
const onboardHistorySizeMB = 10240

func onboardHistory(choice string, sizeMB uint32) (wa.HistorySyncLimits, time.Duration) {
	switch choice {
	case onboard.History1Year:
		return wa.HistorySyncLimits{Full: true, Days: 365, SizeMB: sizeMB}, 3 * time.Minute
	case onboard.History3Years:
		return wa.HistorySyncLimits{Full: true, Days: 3 * 365, SizeMB: sizeMB}, 3 * time.Minute
	case onboard.HistoryAll:
		return wa.HistorySyncLimits{Full: true, SizeMB: sizeMB}, 3 * time.Minute
	}
	return wa.HistorySyncLimits{}, 30 * time.Second
}

func accountNumber(jid string) string {
	user, _, _ := strings.Cut(jid, "@")
	user, _, _ = strings.Cut(user, ":")
	return user
}

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("/usr/bin/open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func newOnboardCmd(flags *rootFlags) *cobra.Command {
	var (
		noOpen  bool
		timeout time.Duration
		history string
		sizeMB  int
	)
	cmd := &cobra.Command{
		Use:   "onboard",
		Short: "Guided setup in the browser: link WhatsApp (QR or phone code) and pick the write mode",
		Long: "Opens a one-time page on 127.0.0.1 where the user links this device (QR code or a pairing\n" +
			"code for their number), picks how much history to load, waits for the first history sync and\n" +
			"picks the write mode. --history preselects the history choice; the person can still change it.\n" +
			"It only matters while linking: an already linked device keeps what it got. The agent\n" +
			"that runs this never sees the QR or the code. Use --account NAME to link or reopen a named account.\n" +
			"With --json, progress is JSON lines on stdout:\n" +
			"already_logged_in, history_ignored, url, waiting_method, waiting_scan, waiting_code, linked, waiting_mode, mode,\n" +
			"synced, mode_error, done, error (the page offers a retry; keep waiting), timeout.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := flags.requireWritable(); err != nil {
				return err
			}
			if !onboard.ValidHistory(history) {
				return fmt.Errorf("invalid argument %q for \"--history\" flag: want recent, 1y, 3y or all", history)
			}
			size, err := historyLimitValue("--history-size-mb", sizeMB)
			if err != nil {
				return fmt.Errorf("invalid argument %d for \"--history-size-mb\" flag: %w", sizeMB, err)
			}
			var mu sync.Mutex
			waitTimer := time.NewTimer(timeout)
			defer waitTimer.Stop()
			emit := func(e onboard.Event) {
				mu.Lock()
				defer mu.Unlock()
				if e.Event == "linked" || e.Event == "already_logged_in" {
					waitTimer.Stop()
				}
				if flags.asJSON {
					b, _ := json.Marshal(e)
					fmt.Fprintln(os.Stdout, string(b))
					return
				}
				fmt.Fprintln(os.Stderr, out.SanitizeHuman(e.String()))
			}

			target := *flags
			if flags.account != "" && flags.storeDir == "" {
				account, err := registerAccount(config.DefaultConfigPath(), flags, flags.account, true)
				if err != nil {
					return err
				}
				target.account = ""
				target.storeDir = account.StoreDir
			}
			storeDir, err := resolveStoreDir(&target)
			if err != nil {
				return err
			}
			var linkedAccount string
			if authed, linked, err := readOnlyAuthStatus(storeDir); err == nil && authed {
				linkedAccount = accountNumber(linked)
			}

			ctx, stop := signalContextWithEvents(out.NewEventWriter(os.Stderr, false))
			defer stop()

			sess, err := onboard.Start(ctx, onboard.Options{
				Driver:        waLoginDriver{flags: &target, sizeMB: size},
				Profile:       flags.account,
				SetMode:       guard.SaveBrowserMode,
				LinkedAccount: linkedAccount,
				History:       history,
				CurrentMode: func() guard.Mode {
					st, err := guard.Load()
					if err != nil {
						return ""
					}
					return st.Mode
				},
				Emit:           emit,
				NormalizePhone: normalizePairPhone,
			})
			if err != nil {
				return err
			}
			defer sess.Close()
			if linkedAccount != "" && history != onboard.HistoryRecent {
				emit(onboard.Event{Event: "history_ignored", History: history, Message: "unlink the device (wacli auth logout) and run onboard again to load more history, or use wacli history backfill per chat"})
			}
			if !noOpen {
				if err := openBrowser(sess.URL); err != nil && !flags.asJSON {
					fmt.Fprintln(os.Stderr, "Could not open the browser; open the link above yourself.")
				}
			}
			select {
			case <-sess.Done:
				select {
				case <-sess.Shown:
				case <-time.After(5 * time.Second):
				}
				return nil
			case <-waitTimer.C:
				emit(onboard.Event{Event: "timeout"})
				return fmt.Errorf("the device was not linked within %s", timeout)
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "don't open the browser, just print the link")
	cmd.Flags().StringVar(&history, "history", onboard.HistoryRecent, "history to preselect on the page: recent (about 3 months), 1y, 3y or all (the phone decides what it sends)")
	cmd.Flags().IntVar(&sizeMB, "history-size-mb", onboardHistorySizeMB, "megabytes the phone may put into a full history sync (1y, 3y, all); 0 leaves it to the phone, which was seen stopping at about 50 MB")
	cmd.Flags().DurationVar(&timeout, "wait", 15*time.Minute, "give up if the device is not linked after this long (the history sync after linking is not cut short)")
	return cmd
}
