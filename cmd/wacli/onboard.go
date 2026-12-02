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
	"github.com/spf13/cobra"
)

// waLoginDriver links the device through the same sync path as `wacli auth`,
// with quiet presence so the phone keeps its notifications.
type waLoginDriver struct{ flags *rootFlags }

func (d waLoginDriver) Login(ctx context.Context, m onboard.Method, h onboard.Hooks) (int64, error) {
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
		IdleExit:        30 * time.Second,
		AfterConnect: func(context.Context) error {
			h.OnLinked(accountNumber(a.WA().LinkedJID()))
			return nil
		},
	})
	return res.MessagesStored, err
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
	)
	cmd := &cobra.Command{
		Use:   "onboard",
		Short: "Guided setup in the browser: link WhatsApp (QR or phone code) and pick the write mode",
		Long: "Opens a one-time page on 127.0.0.1 where the user links this device (QR code or a pairing\n" +
			"code for their number), waits for the first history sync and picks the write mode. The agent\n" +
			"that runs this never sees the QR or the code. Use --account NAME to link or reopen a named account.\n" +
			"With --json, progress is JSON lines on stdout:\n" +
			"already_logged_in, url, waiting_method, waiting_scan, waiting_code, linked, waiting_mode, mode,\n" +
			"synced, mode_error, done, error (the page offers a retry; keep waiting), timeout.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := flags.requireWritable(); err != nil {
				return err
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
				Driver:        waLoginDriver{flags: &target},
				Profile:       flags.account,
				SetMode:       guard.SaveBrowserMode,
				LinkedAccount: linkedAccount,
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
	cmd.Flags().DurationVar(&timeout, "wait", 15*time.Minute, "give up if the device is not linked after this long (the history sync after linking is not cut short)")
	return cmd
}
