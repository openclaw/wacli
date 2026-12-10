package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mdp/qrterminal/v3"
	appPkg "github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/passkey"
	"github.com/openclaw/wacli/internal/wa"
	"github.com/spf13/cobra"
	"go.mau.fi/whatsmeow/types"
)

type authOptions struct {
	follow         bool
	idleExit       time.Duration
	downloadMedia  bool
	qrFormat       string
	phone          string
	historyDays    int
	historyPerChat int
	fullHistory    bool
	historySizeMB  int
	passkeyMode    string
	passkeyDevice  string
	passkeyFile    string
	passkeyOrigin  string
	passkeyPIN     bool
}

type validatedAuthOptions struct {
	qrFormat      string
	pairPhone     string
	historyLimits wa.HistorySyncLimits
	passkeyAuth   passkey.Authenticator
}

func newAuthCmd(flags *rootFlags) *cobra.Command {
	opts := authOptions{idleExit: 30 * time.Second, qrFormat: "terminal"}

	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Authenticate with WhatsApp (QR) and bootstrap sync",
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := runAuth(flags, opts)
			if err != nil {
				return err
			}

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, map[string]any{
					"authenticated":   true,
					"messages_stored": res.MessagesStored,
				})
			}

			fmt.Fprintf(os.Stdout, "Authenticated. Messages stored: %d\n", res.MessagesStored)
			return nil
		},
	}

	addAuthFlags(cmd, &opts)

	cmd.AddCommand(newAuthStatusCmd(flags))
	cmd.AddCommand(newAuthLogoutCmd(flags))

	return cmd
}

func addAuthFlags(cmd *cobra.Command, opts *authOptions) {
	cmd.Flags().BoolVar(&opts.follow, "follow", false, "keep syncing after auth")
	cmd.Flags().DurationVar(&opts.idleExit, "idle-exit", 30*time.Second, "exit after being idle (bootstrap/once modes)")
	cmd.Flags().BoolVar(&opts.downloadMedia, "download-media", false, "download media in the background during sync")
	cmd.Flags().StringVar(&opts.qrFormat, "qr-format", "terminal", "QR output format: terminal or text")
	cmd.Flags().StringVar(&opts.phone, "phone", "", "pair by phone number instead of QR code")
	cmd.Flags().IntVar(&opts.historyDays, "history-days", 0, "days of history to ask the phone for while pairing (0 = no limit, what the phone decides)")
	cmd.Flags().IntVar(&opts.historyPerChat, "history-max-per-chat", 0, "cap the messages each chat brings while pairing (0 = no cap)")
	cmd.Flags().BoolVar(&opts.fullHistory, "full-history", false, "ask the phone for a full history sync instead of its recent window (--history-days then sets how far back)")
	cmd.Flags().IntVar(&opts.historySizeMB, "history-size-mb", 0, "megabytes the phone may put into the full history sync (0 = what the phone decides; needs --full-history)")
	cmd.Flags().StringVar(&opts.passkeyMode, "passkey", "off", "authenticator to answer a WhatsApp passkey challenge with: off, browser, fido2 or soft")
	cmd.Flags().StringVar(&opts.passkeyDevice, "passkey-device", "", "hidraw path of the FIDO2 key to use (default: the only one attached)")
	cmd.Flags().StringVar(&opts.passkeyFile, "passkey-file", "", "key file for --passkey=soft (default: passkey.json in the store)")
	cmd.Flags().StringVar(&opts.passkeyOrigin, "passkey-origin", passkey.DefaultOrigin, "WebAuthn origin to claim when signing")
	cmd.Flags().BoolVar(&opts.passkeyPIN, "passkey-pin", false, "ask the FIDO2 key for a PIN even when only user presence is required")
}

// resolvePasskeyAuthenticator turns the --passkey flags into an authenticator.
// The default, "off", keeps wacli's fail-closed behaviour on a challenge.
func resolvePasskeyAuthenticator(opts authOptions, storeDir string, events *out.EventWriter) (passkey.Authenticator, error) {
	switch strings.ToLower(strings.TrimSpace(opts.passkeyMode)) {
	case "", "off", "none":
		return nil, nil
	case "fido2", "key", "hardware":
		return &FIDO2Authenticator{
			Device:     opts.passkeyDevice,
			RequirePIN: opts.passkeyPIN,
		}, nil
	case "browser", "chrome", "bridge":
		// The browser holds the key; wacli only relays the challenge and
		// the assertion. With --events the handoff goes out as NDJSON
		// instead of prose, so the lifecycle stream stays parseable.
		return &passkey.Browser{Out: os.Stderr, In: os.Stdin, Events: events}, nil
	case "soft", "software":
		path := opts.passkeyFile
		if path == "" {
			path = filepath.Join(storeDir, "passkey.json")
		}
		return &passkey.Soft{Path: path}, nil
	default:
		return nil, fmt.Errorf("unknown --passkey mode %q: use off, browser, fido2 or soft", opts.passkeyMode)
	}
}

// FIDO2Authenticator is an alias kept so the flag plumbing reads clearly.
type FIDO2Authenticator = passkey.FIDO2

func runAuth(flags *rootFlags, opts authOptions) (appPkg.SyncResult, error) {
	if err := flags.requireWritable(); err != nil {
		return appPkg.SyncResult{}, err
	}
	validated, err := validateAuthOptions(flags, opts)
	if err != nil {
		return appPkg.SyncResult{}, err
	}
	maxMessages, maxDBSize, err := resolveSyncStorageLimits(syncStorageLimitFlags{})
	if err != nil {
		return appPkg.SyncResult{}, err
	}
	// Pairing carries these limits, so they must be set before the handshake.
	wa.SetHistorySyncLimits(validated.historyLimits)
	ctx, stop := signalContextWithEvents(out.NewEventWriter(os.Stderr, flags.events))
	defer stop()

	a, lk, err := newApp(ctx, flags, true, true)
	if err != nil {
		return appPkg.SyncResult{}, err
	}
	defer closeApp(a, lk)

	if err := authSessionError(a.StoreDir()); err != nil {
		return appPkg.SyncResult{}, err
	}

	mode := appPkg.SyncModeBootstrap
	if opts.follow {
		mode = appPkg.SyncModeFollow
	}

	if a.Events().Enabled() {
		_ = a.Events().Emit("auth_starting", nil)
	} else {
		fmt.Fprintln(os.Stderr, "Starting authentication…")
	}
	res, err := a.Sync(ctx, appPkg.SyncOptions{
		Mode:                 mode,
		AllowQR:              true,
		DownloadMedia:        opts.downloadMedia,
		RefreshContacts:      true,
		RefreshGroups:        true,
		RefreshChannels:      true,
		IdleExit:             opts.idleExit,
		OnQRCode:             authQRWriter(validated.qrFormat, os.Stdout, os.Stderr, a.Events()),
		PairPhoneNumber:      validated.pairPhone,
		OnPairCode:           authPairCodeWriter(validated.pairPhone, os.Stderr, a.Events()),
		PasskeyAuthenticator: validated.passkeyAuth,
		PasskeyOrigin:        opts.passkeyOrigin,
		ConfirmPasskeyCode:   authPasskeyConfirmer(os.Stderr, os.Stdin, a.Events()),
		MaxMessages:          maxMessages,
		MaxDBSizeBytes:       maxDBSize,
		WarnNoLimits:         true,
	})
	if err == nil {
		err = authSessionError(a.StoreDir())
	}
	return res, err
}

func authSessionError(storeDir string) error {
	revoked, err := appPkg.SessionRevoked(storeDir)
	if err != nil {
		return err
	}
	if revoked {
		return fmt.Errorf("WhatsApp session was revoked; run `wacli auth logout`, then `wacli auth` or `wacli auth --phone NUMBER` to pair again")
	}
	return nil
}

func validateAuthOptions(flags *rootFlags, opts authOptions) (validatedAuthOptions, error) {
	qrFormat, err := normalizeAuthQRFormat(opts.qrFormat)
	if err != nil {
		return validatedAuthOptions{}, err
	}
	if flags.asJSON && qrFormat == "text" {
		return validatedAuthOptions{}, fmt.Errorf("--qr-format=text cannot be combined with --json because both write to stdout")
	}
	pairPhone, err := normalizePairPhone(opts.phone)
	if err != nil {
		return validatedAuthOptions{}, err
	}
	historyLimits, err := normalizeHistoryLimits(opts)
	if err != nil {
		return validatedAuthOptions{}, err
	}
	// The raw --store flag is empty for a named account, an environment
	// store or the default, so resolve it the way the app does; otherwise
	// the key lands in the working directory and is shared between
	// accounts.
	storeDir, err := resolveStoreDir(flags)
	if err != nil {
		return validatedAuthOptions{}, err
	}
	passkeyAuth, err := resolvePasskeyAuthenticator(opts, storeDir, out.NewEventWriter(os.Stderr, flags.events))
	if err != nil {
		return validatedAuthOptions{}, err
	}
	return validatedAuthOptions{
		qrFormat:      qrFormat,
		pairPhone:     pairPhone,
		historyLimits: historyLimits,
		passkeyAuth:   passkeyAuth,
	}, nil
}

// normalizeHistoryLimits checks both limits fit the pairing field before they
// are converted to it. Without the upper bound a value above the uint32 range
// would wrap - 4294967296 becomes 0 - and a request for a bounded history
// would silently turn into a request for all of it.
func normalizeHistoryLimits(opts authOptions) (wa.HistorySyncLimits, error) {
	days, err := historyLimitValue("--history-days", opts.historyDays)
	if err != nil {
		return wa.HistorySyncLimits{}, err
	}
	perChat, err := historyLimitValue("--history-max-per-chat", opts.historyPerChat)
	if err != nil {
		return wa.HistorySyncLimits{}, err
	}
	sizeMB, err := historyLimitValue("--history-size-mb", opts.historySizeMB)
	if err != nil {
		return wa.HistorySyncLimits{}, err
	}
	// The size only bounds a full sync; without one it would be ignored.
	if sizeMB > 0 && !opts.fullHistory {
		return wa.HistorySyncLimits{}, fmt.Errorf("--history-size-mb needs --full-history")
	}
	return wa.HistorySyncLimits{Days: days, MaxPerChat: perChat, Full: opts.fullHistory, SizeMB: sizeMB}, nil
}

func historyLimitValue(flag string, value int) (uint32, error) {
	if value < 0 {
		return 0, fmt.Errorf("%s cannot be negative", flag)
	}
	if int64(value) > math.MaxUint32 {
		return 0, fmt.Errorf("%s cannot be above %d", flag, uint32(math.MaxUint32))
	}
	return uint32(value), nil
}

func normalizePairPhone(phone string) (string, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return "", nil
	}
	jid, err := wa.ParseUserOrJID(phone)
	if err != nil {
		return "", fmt.Errorf("invalid --phone: %w", err)
	}
	if jid.Server != types.DefaultUserServer || jid.Device != 0 {
		return "", fmt.Errorf("invalid --phone: must be an international phone number")
	}
	return jid.User, nil
}

func normalizeAuthQRFormat(format string) (string, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "terminal"
	}
	switch format {
	case "terminal", "text":
		return format, nil
	default:
		return "", fmt.Errorf("unsupported --qr-format %q (want terminal or text)", format)
	}
}

func authQRWriter(format string, stdout, stderr io.Writer, events *out.EventWriter) func(string) {
	if format == "text" {
		return func(code string) {
			if events.Enabled() {
				_ = events.Emit("qr_code", map[string]any{"code": code})
			}
			fmt.Fprintln(stdout, code)
		}
	}
	return func(code string) {
		if events.Enabled() {
			_ = events.Emit("qr_code", map[string]any{"code": code})
			return
		}
		fmt.Fprintln(stderr, "\nScan this QR code with WhatsApp (Linked Devices):")
		qrterminal.GenerateHalfBlock(code, qrterminal.M, stderr)
		fmt.Fprintln(stderr)
	}
}

func authPairCodeWriter(phone string, stderr io.Writer, events *out.EventWriter) func(string) {
	if phone == "" {
		return nil
	}
	return func(code string) {
		if events.Enabled() {
			_ = events.Emit("pair_code", map[string]any{"phone": phone, "code": code})
			return
		}
		fmt.Fprintf(stderr, "\nPairing code for +%s: %s\n", phone, code)
		fmt.Fprintln(stderr, "On your phone: WhatsApp > Linked Devices > Link a Device > Link with phone number.")
		fmt.Fprintln(stderr, "Enter the code above and keep this command running until authentication completes.")
	}
}

// authPasskeyConfirmer asks whether the linking code matches the phone.
//
// Returning false stops linking before the pairing material is sent, so this
// is the user's last chance to reject a code that does not match. It reads a
// line rather than a key press: the answer has to be deliberate.
func authPasskeyConfirmer(stderr io.Writer, in io.Reader, events *out.EventWriter) func(context.Context, string) (bool, error) {
	return func(ctx context.Context, code string) (bool, error) {
		if events.Enabled() {
			_ = events.Emit("passkey_code", map[string]any{
				"code":   code,
				"prompt": "Answer yes only if this code matches the one on the phone.",
			})
		} else {
			fmt.Fprintf(stderr, "\nPasskey linking code: %s\n", code)
			fmt.Fprintln(stderr, "Your phone is showing a code. Link only if they match.")
			fmt.Fprint(stderr, "Do they match? [y/N]: ")
		}

		answer, err := readConfirmLine(ctx, in)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes":
			return true, nil
		default:
			return false, nil
		}
	}
}

// readConfirmLine reads one line, giving up if the context is cancelled so a
// signal still ends the wait.
func readConfirmLine(ctx context.Context, in io.Reader) (string, error) {
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		scanner := bufio.NewScanner(in)
		if scanner.Scan() {
			ch <- result{line: scanner.Text()}
			return
		}
		if err := scanner.Err(); err != nil {
			ch <- result{err: fmt.Errorf("read confirmation: %w", err)}
			return
		}
		// No input at all: treat it as a refusal, never as acceptance.
		ch <- result{line: ""}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		return res.line, res.err
	}
}

func newAuthStatusCmd(flags *rootFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show authentication status",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			if flags.isReadOnly() {
				storeDir, err := resolveStoreDir(flags)
				if err != nil {
					return err
				}
				authed, linkedJID, err := readOnlyAuthStatus(storeDir)
				if err != nil {
					return err
				}
				if flags.asJSON {
					return out.WriteJSON(os.Stdout, authStatusPayload(authed, linkedJID))
				}
				writeAuthStatus(os.Stdout, authed, linkedJID)
				return nil
			}

			a, lk, err := newApp(ctx, flags, false, true)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			if err := a.OpenWA(); err != nil {
				return err
			}
			authed := a.WA().IsAuthed()
			revoked, err := appPkg.SessionRevoked(a.StoreDir())
			if err != nil {
				return err
			}
			authed = authed && !revoked
			var linkedJID string
			if authed {
				linkedJID = a.WA().LinkedJID()
			}

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, authStatusPayload(authed, linkedJID))
			}
			writeAuthStatus(os.Stdout, authed, linkedJID)
			return nil
		},
	}
}

func authStatusPayload(authed bool, linkedJID string) map[string]any {
	data := map[string]any{"authenticated": authed}
	if !authed || linkedJID == "" {
		return data
	}
	data["linked_jid"] = linkedJID
	if phone := phoneFromLinkedJID(linkedJID); phone != "" {
		data["phone"] = phone
	}
	return data
}

func writeAuthStatus(w io.Writer, authed bool, linkedJID string) {
	if !authed {
		fmt.Fprintln(w, "Not authenticated. Run `wacli auth`.")
		return
	}
	if linkedJID != "" {
		fmt.Fprintf(w, "Authenticated as %s\n", linkedJID)
		return
	}
	fmt.Fprintln(w, "Authenticated.")
}

func phoneFromLinkedJID(linkedJID string) string {
	phone, _, ok := strings.Cut(linkedJID, "@")
	if !ok {
		return ""
	}
	return phone
}

func newAuthLogoutCmd(flags *rootFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Logout (invalidate session)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := flags.requireWritable(); err != nil {
				return err
			}
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, true, true)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			revoked, err := appPkg.SessionRevoked(a.StoreDir())
			if err != nil {
				return err
			}
			if revoked {
				if err := wa.DeleteLocalSession(ctx, filepath.Join(a.StoreDir(), "session.db")); err != nil {
					return err
				}
				if err := appPkg.ClearSessionRevoked(a.StoreDir()); err != nil {
					return err
				}
			} else {
				if err := a.EnsureAuthed(ctx); err != nil {
					return err
				}
				if err := a.Connect(ctx, false, nil); err != nil {
					return err
				}
				if err := a.WA().Logout(ctx); err != nil {
					return err
				}
			}

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, map[string]any{"logged_out": true})
			}
			fmt.Fprintln(os.Stdout, "Logged out.")
			return nil
		},
	}
}
