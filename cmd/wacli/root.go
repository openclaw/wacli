package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/config"
	"github.com/openclaw/wacli/internal/lock"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/wa"
	"github.com/spf13/cobra"
)

const sourceVersion = "0.30.2"

var version string

const releaseLinkerSettingPrefix = "wacli-release-linker-version=["

var releaseLinkerSetting string

func effectiveVersion() string {
	if version == "" && releaseLinkerSetting == "" {
		return sourceVersion
	}
	// Source/HEAD package builds historically set only main.version. Official
	// release artifacts additionally require the marker during verification.
	if version != "" && releaseLinkerSetting == "" {
		return version
	}
	if version != "" && releaseLinkerSetting == releaseLinkerSettingPrefix+version+"]" {
		return version
	}
	return "invalid-release-linker-version"
}

const docsURL = "https://wacli.sh"

type rootFlags struct {
	storeDir   string
	account    string
	asJSON     bool
	fullOutput bool
	events     bool
	timeout    time.Duration
	readOnly   bool
	lockWait   time.Duration
}

func execute(args []string) error {
	root, flags := newRootCmd()
	help, err := checkArguments(root, args)
	if help != nil {
		return help.Help()
	}
	if err == nil {
		root.SetArgs(args)
		err = root.Execute()
	}
	if err != nil {
		writeRootError(*flags, err)
	}
	return err
}

func newRootCmd() (*cobra.Command, *rootFlags) {
	var flags rootFlags

	rootCmd := &cobra.Command{
		Use:           "wacli",
		Short:         "WhatsApp CLI: sync, search, send",
		Long:          "wacli is a WhatsApp CLI for syncing, searching, and sending from local scripts.\n\nDocs: " + docsURL,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       effectiveVersion(),
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			if cmd.Name() == "help" || cmd.DisableFlagParsing {
				return
			}
			applyDeviceLabel()
			wa.SetLibsignalEvents(out.NewEventWriter(os.Stderr, flags.events))
		},
	}
	rootCmd.SetVersionTemplate("wacli {{.Version}}\n")

	rootCmd.PersistentFlags().StringVar(&flags.storeDir, "store", "", "store directory (default: $WACLI_STORE_DIR, XDG state dir on Linux, or ~/.wacli)")
	rootCmd.PersistentFlags().StringVar(&flags.account, "account", "", "named account from config.yaml")
	rootCmd.PersistentFlags().BoolVar(&flags.asJSON, "json", false, "output JSON instead of human-readable text")
	rootCmd.PersistentFlags().BoolVar(&flags.fullOutput, "full", false, "disable truncation in table output")
	rootCmd.PersistentFlags().BoolVar(&flags.events, "events", false, "emit machine-readable NDJSON lifecycle events on stderr")
	rootCmd.PersistentFlags().DurationVar(&flags.timeout, "timeout", 5*time.Minute, "command timeout (non-sync commands)")
	rootCmd.PersistentFlags().DurationVar(&flags.lockWait, "lock-wait", 0, "wait for the store lock before failing (write commands); a running sync --follow takes supported commands at once")
	rootCmd.PersistentFlags().BoolVar(&flags.readOnly, "read-only", false, "reject commands that intentionally write WhatsApp or the local store (or set WACLI_READONLY=1)")

	rootCmd.AddCommand(newVersionCmd())
	rootCmd.AddCommand(newAccountsCmd(&flags))
	rootCmd.AddCommand(newDoctorCmd(&flags))
	rootCmd.AddCommand(newAuthCmd(&flags))
	rootCmd.AddCommand(newSyncCmd(&flags))
	rootCmd.AddCommand(newMessagesCmd(&flags))
	rootCmd.AddCommand(newCallsCmd(&flags))
	rootCmd.AddCommand(newSendCmd(&flags))
	rootCmd.AddCommand(newPollCmd(&flags))
	rootCmd.AddCommand(newPollsCmd(&flags))
	rootCmd.AddCommand(newMediaCmd(&flags))
	rootCmd.AddCommand(newContactsCmd(&flags))
	rootCmd.AddCommand(newChatsCmd(&flags))
	rootCmd.AddCommand(newLabelsCmd(&flags))
	rootCmd.AddCommand(newGroupsCmd(&flags))
	rootCmd.AddCommand(newChannelsCmd(&flags))
	rootCmd.AddCommand(newHistoryCmd(&flags))
	rootCmd.AddCommand(newPresenceCmd(&flags))
	rootCmd.AddCommand(newProfileCmd(&flags))
	rootCmd.AddCommand(newDocsCmd(&flags))
	rootCmd.AddCommand(newStoreCmd(&flags))

	rootCmd.InitDefaultHelpCmd()
	rootCmd.InitDefaultCompletionCmd()
	return rootCmd, &flags
}

func writeRootError(flags rootFlags, err error) {
	if err == nil {
		return
	}
	if flags.events {
		_ = out.NewEventWriter(os.Stderr, true).Emit("error", map[string]any{"message": err.Error()})
		return
	}
	_ = out.WriteError(os.Stderr, flags.asJSON, err)
}

func newApp(ctx context.Context, flags *rootFlags, needLock bool, allowUnauthed bool) (*app.App, *lock.Lock, error) {
	storeDir, err := resolveStoreDir(flags)
	if err != nil {
		return nil, nil, err
	}

	var lk *lock.Lock
	if needLock {
		lk, err = lock.AcquireWithTimeout(ctx, storeDir, flags.lockWait)
		if err != nil {
			return nil, nil, err
		}
	}
	return openStoreApp(flags, storeDir, lk, allowUnauthed)
}

// newAppOrDelegate opens a writable app, or lets a running sync --follow do the
// command while it holds the store lock. A nil app means the command is over:
// return the error, which is nil when sync completed the command.
//
// delegate hands the command to sync. It must return an error matching
// lock.ErrLocked only when nothing reached sync, because --lock-wait then keeps
// waiting for the lock or for another sync. Any other result is final, so a
// command that may have run is never repeated.
func newAppOrDelegate(ctx context.Context, flags *rootFlags, delegate func(lockErr error) error) (*app.App, *lock.Lock, error) {
	storeDir, err := resolveStoreDir(flags)
	if err != nil {
		return nil, nil, err
	}
	var result error
	delegated := false
	lk, err := lock.AcquireUnless(ctx, storeDir, flags.lockWait, func(lockErr error) bool {
		// Other writers hold the lock without a socket, and so does a sync that
		// is still starting. Wait for those before doing any delegation work.
		if !syncAcceptsDelegates(ctx, storeDir) {
			return false
		}
		result = delegate(lockErr)
		delegated = !lock.IsLocked(result)
		return delegated
	})
	if delegated {
		return nil, nil, result
	}
	if err != nil {
		if lock.IsLocked(err) {
			err = delegate(err)
		}
		return nil, nil, err
	}
	return openStoreApp(flags, storeDir, lk, false)
}

func openStoreApp(flags *rootFlags, storeDir string, lk *lock.Lock, allowUnauthed bool) (*app.App, *lock.Lock, error) {
	a, err := app.New(app.Options{
		StoreDir:      storeDir,
		Version:       effectiveVersion(),
		JSON:          flags.asJSON,
		Events:        out.NewEventWriter(os.Stderr, flags.events),
		AllowUnauthed: allowUnauthed,
		ReadOnly:      flags.isReadOnly(),
	})
	if err != nil {
		if lk != nil {
			_ = lk.Release()
		}
		return nil, nil, err
	}

	return a, lk, nil
}

func openLiveApp(ctx context.Context, flags *rootFlags) (*app.App, *lock.Lock, error) {
	a, lk, err := newApp(ctx, flags, true, false)
	if err != nil {
		return nil, nil, err
	}
	if err := connectAuthenticated(ctx, a); err != nil {
		closeApp(a, lk)
		return nil, nil, err
	}
	return a, lk, nil
}

// Commands that delegate on lock contention must handle newApp errors before connecting.
func connectAuthenticated(ctx context.Context, a *app.App) error {
	if err := a.EnsureAuthed(ctx); err != nil {
		return err
	}
	return a.Connect(ctx, false, nil)
}

func resolveStoreDir(flags *rootFlags) (string, error) {
	storeDir := ""
	account := ""
	if flags != nil {
		storeDir = flags.storeDir
		account = strings.TrimSpace(flags.account)
	}
	if storeDir != "" && account != "" {
		return "", fmt.Errorf("--store and --account cannot be combined")
	}
	switch {
	case storeDir != "":
	case account != "":
		resolved, _, err := config.ResolveAccountStore(config.DefaultConfigPath(), account)
		if err != nil {
			return "", err
		}
		storeDir = resolved
	case os.Getenv(config.EnvStoreDir) != "":
		storeDir = config.DefaultStoreDir()
	default:
		path := config.DefaultConfigPath()
		cfg, _, err := config.LoadAccountsConfigIfExists(path)
		if err != nil {
			return "", err
		}
		if account, ok := cfg.Account(path, cfg.DefaultAccount); ok {
			storeDir = account.StoreDir
		} else {
			storeDir = config.DefaultStoreDir()
		}
	}
	storeDir, _ = filepath.Abs(storeDir)
	return storeDir, nil
}

func (f *rootFlags) isReadOnly() bool {
	if f == nil {
		return false
	}
	if f.readOnly {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("WACLI_READONLY"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (f *rootFlags) requireWritable() error {
	if f.isReadOnly() {
		return fmt.Errorf("read-only mode: command would intentionally modify WhatsApp or the local store")
	}
	return nil
}

func withTimeout(ctx context.Context, flags *rootFlags) (context.Context, context.CancelFunc) {
	if flags.timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, flags.timeout)
}

func closeApp(a *app.App, lk *lock.Lock) {
	if a != nil {
		a.Close()
	}
	if lk != nil {
		_ = lk.Release()
	}
}
