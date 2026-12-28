package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/sqliteutil"
	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type WAClient interface {
	Close()
	Disconnect()
	IsAuthed() bool
	IsConnected() bool
	PhoneRecoveryPending() bool
	SetAutoReconnect(enabled bool) (previous bool, ok bool)
	Connect(ctx context.Context, opts wa.ConnectOptions) error

	AddEventHandler(handler func(any)) uint32
	AddEventHandlerWithSuccessStatus(handler func(any) bool) uint32
	RemoveEventHandler(id uint32)
	ReconnectWithBackoff(ctx context.Context, minDelay, maxDelay time.Duration, opts wa.ConnectOptions) error

	ResolveChatName(ctx context.Context, chat types.JID, pushName string) string
	ResolveLIDToPN(ctx context.Context, jid types.JID) types.JID
	ResolvePNToLID(ctx context.Context, jid types.JID) types.JID
	CachedPNToLID(ctx context.Context, jid types.JID) types.JID
	GetUserInfo(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error)
	IsOnWhatsApp(ctx context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error)
	GetContact(ctx context.Context, jid types.JID) (types.ContactInfo, error)
	GetAllContacts(ctx context.Context) (map[types.JID]types.ContactInfo, error)

	GetJoinedGroups(ctx context.Context) ([]*types.GroupInfo, error)
	StoreGroupIdentities(context.Context, *types.GroupInfo) error
	GroupInfoSnapshot(ctx context.Context, jid types.JID) (*types.GroupInfo, error)
	GetGroupInfo(ctx context.Context, jid types.JID) (*types.GroupInfo, error)
	CreateGroup(ctx context.Context, req wa.CreateGroupRequest) (*types.GroupInfo, error)
	SetGroupName(ctx context.Context, jid types.JID, name string) error
	SetGroupTopic(ctx context.Context, jid types.JID, topic string) error
	SetGroupAnnounce(ctx context.Context, jid types.JID, announce bool) error
	SetGroupLocked(ctx context.Context, jid types.JID, locked bool) error
	SetGroupPhoto(ctx context.Context, jid types.JID, avatar []byte) (string, error)
	SetGroupJoinApproval(ctx context.Context, jid types.JID, required bool) error
	SetGroupAdminAdd(ctx context.Context, jid types.JID, adminsOnly bool) error
	LinkGroup(ctx context.Context, community, group types.JID) error
	UnlinkGroup(ctx context.Context, community, group types.JID) error
	GetSubGroups(ctx context.Context, community types.JID) ([]*types.GroupLinkTarget, error)
	UpdateGroupParticipants(ctx context.Context, group types.JID, users []types.JID, action wa.GroupParticipantAction) ([]types.GroupParticipant, error)
	GetGroupRequestParticipants(ctx context.Context, group types.JID) ([]types.GroupParticipantRequest, error)
	UpdateGroupRequestParticipants(ctx context.Context, group types.JID, users []types.JID, action wa.GroupParticipantRequestAction) ([]types.GroupParticipant, error)
	GetGroupInviteLink(ctx context.Context, group types.JID, reset bool) (string, error)
	JoinGroupWithLink(ctx context.Context, code string) (types.JID, error)
	LeaveGroup(ctx context.Context, group types.JID) error

	GetNewsletterInfoWithInvite(ctx context.Context, key string) (*types.NewsletterMetadata, error)
	FollowNewsletter(ctx context.Context, jid types.JID) error
	UnfollowNewsletter(ctx context.Context, jid types.JID) error
	GetSubscribedNewsletters(ctx context.Context) ([]*types.NewsletterMetadata, error)
	GetNewsletterInfo(ctx context.Context, jid types.JID) (*types.NewsletterMetadata, error)

	SendText(ctx context.Context, to types.JID, text string) (types.MessageID, error)
	SendProtoMessage(ctx context.Context, to types.JID, msg *waProto.Message) (types.MessageID, error)
	SendProtoMessageWithExtra(ctx context.Context, to types.JID, msg *waProto.Message, mediaHandle string) (types.MessageID, error)
	SendReaction(ctx context.Context, chat, sender types.JID, targetID types.MessageID, reaction string) (types.MessageID, error)
	SendPoll(ctx context.Context, to types.JID, name string, options []string, selectable int, ephemeral bool) (types.MessageID, error)
	SendPollVote(ctx context.Context, pollInfo *types.MessageInfo, options []string) (types.MessageID, error)
	DecryptPollVote(ctx context.Context, evt *events.Message) (*waE2E.PollVoteMessage, error)
	DecryptComment(ctx context.Context, evt *events.Message) (*waE2E.Message, error)
	DecryptSecretEncryptedMessage(ctx context.Context, evt *events.Message) (*waE2E.Message, error)
	RevokeMessage(ctx context.Context, chat, sender types.JID, targetID types.MessageID) (types.MessageID, error)
	DeleteMessageForMe(ctx context.Context, info types.MessageInfo, deleteMedia bool) error
	DeleteMessageForMeOnce(ctx context.Context, info types.MessageInfo) error
	EditMessage(ctx context.Context, chat types.JID, targetID types.MessageID, text string, mentionedJIDs []string) (types.MessageID, error)
	ArchiveChat(ctx context.Context, target types.JID, archive bool, lastMsgTS time.Time, lastMsgKey *waCommon.MessageKey, beforeApply func()) ([]any, error)
	PinChat(ctx context.Context, target types.JID, pin bool, beforeApply func()) ([]any, error)
	MuteChat(ctx context.Context, target types.JID, mute bool, duration time.Duration, beforeApply func()) ([]any, error)
	MarkChatAsRead(ctx context.Context, target types.JID, read bool, lastMsgTS time.Time, lastMsgKey *waCommon.MessageKey, beforeApply func()) ([]any, error)
	Upload(ctx context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error)
	UploadNewsletter(ctx context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error)
	DownloadMediaToFile(ctx context.Context, directPath string, encFileHash, fileHash, mediaKey []byte, fileLength uint64, mediaType, mmsType string, targetPath string, maxSize int64) (int64, error)
	DownloadRetriedMediaToFile(ctx context.Context, directPath string, fileHash, mediaKey []byte, fileLength uint64, mediaType, targetPath string, maxSize int64) (int64, error)
	SendMediaRetryReceipt(ctx context.Context, info *types.MessageInfo, mediaKey []byte) error
	MarkRead(ctx context.Context, ids []types.MessageID, timestamp time.Time, chat, sender types.JID, addressing types.AddressingMode) (types.ReceiptType, error)

	SendChatPresence(ctx context.Context, jid types.JID, state types.ChatPresence, media types.ChatPresenceMedia) error
	SendPresence(ctx context.Context, presence types.Presence) error
	SubscribePresence(ctx context.Context, jid types.JID) error
	ParseWebMessage(chatJID types.JID, webMsg *waWeb.WebMessageInfo) (*events.Message, error)
	DecryptReaction(ctx context.Context, reaction *events.Message) (*waProto.ReactionMessage, error)
	SendHistorySyncReceipt(ctx context.Context, id types.MessageID) error
	DownloadHistorySync(ctx context.Context, notif *waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error)
	DeleteHistorySyncMedia(ctx context.Context, notif *waE2E.HistorySyncNotification) error
	RequestHistorySyncOnDemand(ctx context.Context, lastKnown types.MessageInfo, count int) (types.MessageID, error)
	FetchAppState(ctx context.Context, name string, fullSync, onlyIfNotSynced bool) error
	FetchAppStateEvents(ctx context.Context, name string, fullSync, onlyIfNotSynced bool) ([]any, error)
	RequestAppStateRecovery(ctx context.Context, name string) (types.MessageID, error)
	HasLocalAppState(ctx context.Context, name string) (bool, error)
	ContactJournal() *wa.ContactStoreJournal
	Logout(ctx context.Context) error
	LinkedJID() string
	LinkedLID() string

	SetProfilePicture(ctx context.Context, avatar []byte) (string, error)
	GetProfilePictureInfo(ctx context.Context, jid types.JID, preview bool, existingID string) (*types.ProfilePictureInfo, error)
	SetStatusMessage(ctx context.Context, msg string) error
	SetProfileName(ctx context.Context, name string) error
	SendAppStatePatch(ctx context.Context, patch appstate.PatchInfo, beforeApply func()) ([]any, error)
	GetBusinessProfile(ctx context.Context, jid types.JID) (*types.BusinessProfile, error)
}

type Options struct {
	StoreDir      string
	Version       string
	JSON          bool
	Events        *out.EventWriter
	AllowUnauthed bool
	ReadOnly      bool
}

type App struct {
	opts                    Options
	waMu                    sync.Mutex
	wa                      WAClient
	sessionState            *sessionObservation
	sessionHandler          uint32
	ingestion               ingestionOwner
	scheduledMu             sync.Mutex
	connectGate             chan struct{}
	sessionResolver         *readOnlySessionResolver
	db                      *store.DB
	statusMu                sync.Mutex
	status                  *syncStatus
	chatStateSync           chan struct{}
	appStatePersist         appStatePersistenceSequencer
	archiveSnapshots        archiveSnapshots
	archiveWrites           archiveWrites
	chatStateHandlers       atomic.Int32
	archiveObservationMu    sync.Mutex
	archiveObserved         map[string]int64
	archiveSettingObserved  *events.UnarchiveChatsSetting
	appStateRecoveryWorkers sync.WaitGroup
	appStateRecoveryMu      sync.Mutex
	appStateRecoveryClosing bool
	// Background continuations of recovery attempts the primary answered late,
	// at most one per collection. Guarded by appStateRecoveryMu.
	lateRecoveries   map[string]*lateAppStateRecovery
	lateRecoveryStop chan struct{}
	manualFetchMu    sync.Mutex
	manualFetches    map[string]int
	// contactDrainMu serializes drains of the contact store journal from
	// snapshot to acknowledgement, and guards contactDebts: the write-ahead
	// intents of this process's contact saves, each settled by the first
	// drain that mirrors the journal through the writes of its send.
	contactDrainMu sync.Mutex
	contactDebts   []contactDebt
	// Degraded app-state mode: collections whose last full sync is known not
	// to verify (mirrored durably in wacli.db and rehydrated once per
	// process), and the time of the last background recovery request per
	// collection. Guarded by appStateDegradedMu.
	appStateDegradedMu        sync.Mutex
	appStateFullSyncLoaded    bool
	appStateFullSyncBroken    map[string]bool
	appStateRecoveryRequested map[string]time.Time
	heartbeatLast             atomic.Int64
	groupInfo                 groupInfoCache
	presenceWatch             presenceWatch
}

func New(opts Options) (*App, error) {
	if opts.StoreDir == "" {
		return nil, fmt.Errorf("store dir is required")
	}

	indexPath := filepath.Join(opts.StoreDir, "wacli.db")

	var (
		db  *store.DB
		err error
	)
	if opts.ReadOnly {
		db, err = store.OpenReadOnly(indexPath)
	} else {
		db, err = store.Open(indexPath)
	}
	if err != nil {
		return nil, err
	}

	chatStateSync := make(chan struct{}, 1)
	chatStateSync <- struct{}{}
	a := &App{opts: opts, db: db, chatStateSync: chatStateSync}
	if !opts.ReadOnly {
		if err := sqliteutil.RestrictFiles(filepath.Join(opts.StoreDir, "session.db")); err != nil {
			_ = db.Close()
			return nil, err
		}
		fields, through, err := db.PendingChatArchiveFields()
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("load pending archive writes: %w", err)
		}
		a.archiveWrites.through = through
		a.archiveWrites.missing = make(map[archiveKey]store.ChatArchiveField)
		for _, field := range fields {
			a.archiveWrites.require(field)
		}
	}
	return a, nil
}

type callerKey struct{}

// WithCaller lets a delegated change finish after its caller disconnects, while
// the waits before and after the change still end with the caller.
func WithCaller(ctx, caller context.Context) context.Context {
	return context.WithValue(ctx, callerKey{}, caller)
}

// CallerContext returns the caller's context, or ctx itself without one.
func CallerContext(ctx context.Context) context.Context {
	if caller, ok := ctx.Value(callerKey{}).(context.Context); ok {
		return caller
	}
	return ctx
}

type privateReplyChatKey struct{}

// WithPrivateReplyChat passes the verified history destination to the
// pre-send hook, which owns the SDK-generated message ID.
func WithPrivateReplyChat(ctx context.Context, chat types.JID) context.Context {
	return context.WithValue(ctx, privateReplyChatKey{}, chat.ToNonAD())
}

// RecordSendIntent records the local destination before the transport sends.
func (a *App) RecordSendIntent(ctx context.Context, to types.JID, id types.MessageID) error {
	if chat, ok := ctx.Value(privateReplyChatKey{}).(types.JID); ok {
		if to.Server != types.HiddenUserServer || (chat.Server != types.DefaultUserServer && chat != to.ToNonAD()) {
			return fmt.Errorf("invalid private reply destination")
		}
		return a.db.RecordPrivateReplyIntent(ctx, chat.String(), string(id), to.ToNonAD().String())
	}
	return a.db.RecordLocalSendIntent(ctx, canonicalJIDString(a.canonicalStoreJID(ctx, to)), string(id))
}

func (a *App) OpenWA() error {
	a.waMu.Lock()
	defer a.waMu.Unlock()
	if a.opts.ReadOnly {
		if a.wa != nil {
			return nil
		}
		return fmt.Errorf("read-only mode: command would open the WhatsApp session store")
	}
	if a.wa == nil {
		sessionPath := filepath.Join(a.opts.StoreDir, "session.db")
		cli, err := wa.New(wa.Options{StorePath: sessionPath, KeyStateStore: a.db, RecordSendIntent: a.RecordSendIntent})
		if err != nil {
			return err
		}
		a.wa = cli
	}
	a.ensureSessionHandlerLocked()
	return nil
}

func (a *App) ensureSessionHandlerLocked() {
	if a.sessionState == nil {
		state := newSessionObservation(a.opts.StoreDir)
		a.sessionState = state
		a.sessionHandler = a.wa.AddEventHandlerWithSuccessStatus(func(evt any) bool {
			a.observeSessionState(state, evt)
			return a.dispatchSessionEvent(evt)
		})
		a.connectGate = make(chan struct{}, 1)
		a.connectGate <- struct{}{}
	}
}

func (a *App) Close() {
	a.ingestion.finishBacklog()
	a.appStateRecoveryMu.Lock()
	alreadyClosing := a.appStateRecoveryClosing
	a.appStateRecoveryClosing = true
	if a.lateRecoveryStop != nil {
		close(a.lateRecoveryStop)
		a.lateRecoveryStop = nil
	}
	a.appStateRecoveryMu.Unlock()
	a.waMu.Lock()
	waClient := a.wa
	sessionResolver := a.sessionResolver
	sessionState, sessionHandler := a.sessionState, a.sessionHandler
	a.waMu.Unlock()
	if waClient != nil {
		waClient.Disconnect()
		a.ingestion.close()
	}
	// A completed command frontier may hand later ready tasks to a background
	// drainer. Keep SQLite open until that drainer has finished every write.
	a.appStateRecoveryWorkers.Wait()
	_ = a.appStatePersist.waitIdle(context.Background())
	if !alreadyClosing && a.archiveWrites.retry.Load() {
		if err := a.retryArchiveSnapshot(); err != nil {
			a.warnAppStateRecovery(string(appstate.WAPatchRegularLow), err)
		}
	}
	if !alreadyClosing {
		a.drainIncompleteArchiveSnapshot(false)
	}
	if sessionResolver != nil {
		_ = sessionResolver.Close()
	}
	if waClient != nil {
		// Keep refusing late dispatch until the session buffer is closed.
		waClient.Close()
		if sessionState != nil {
			waClient.RemoveEventHandler(sessionHandler)
		}
	}
	if !alreadyClosing {
		// Catch dispatch that was still in flight at Disconnect.
		a.drainIncompleteArchiveSnapshot(true)
	}
	if a.db != nil {
		_ = a.db.Close()
	}
}

func (a *App) EnsureAuthed(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := a.OpenWA(); err != nil {
		return err
	}
	if a.wa.IsAuthed() {
		if a.opts.ReadOnly {
			return nil
		}
		return a.migrateHistoricalLIDs(ctx)
	}
	return fmt.Errorf("not authenticated; run `wacli auth`")
}

func (a *App) WA() WAClient {
	a.waMu.Lock()
	defer a.waMu.Unlock()
	return a.wa
}

type LocalResolver interface {
	ResolveChatName(context.Context, types.JID, string) string
	ResolveLIDToPN(context.Context, types.JID) types.JID
	ResolvePNToLID(context.Context, types.JID) types.JID
}

func (a *App) LocalResolver() (LocalResolver, error) {
	if !a.opts.ReadOnly {
		if err := a.OpenWA(); err != nil {
			return nil, err
		}
		return a.WA(), nil
	}
	return a.ReadOnlyResolver()
}

// ReadOnlyResolver reads session identities without opening or upgrading a client store.
func (a *App) ReadOnlyResolver() (LocalResolver, error) {
	a.waMu.Lock()
	defer a.waMu.Unlock()
	if a.sessionResolver != nil {
		return a.sessionResolver, nil
	}
	resolver, err := openReadOnlySessionResolver(filepath.Join(a.opts.StoreDir, "session.db"))
	if err != nil {
		return nil, err
	}
	a.sessionResolver = resolver
	return resolver, nil
}

func (a *App) DB() *store.DB { return a.db }
func (a *App) Events() *out.EventWriter {
	return a.opts.Events
}
func (a *App) StoreDir() string    { return a.opts.StoreDir }
func (a *App) Version() string     { return a.opts.Version }
func (a *App) AllowUnauthed() bool { return a.opts.AllowUnauthed }
func (a *App) ReadOnly() bool      { return a.opts.ReadOnly }

func (a *App) Connect(ctx context.Context, allowQR bool, qrWriter func(string)) error {
	if a.opts.ReadOnly {
		return fmt.Errorf("read-only mode: command would connect to WhatsApp")
	}
	if err := a.OpenWA(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-a.connectGate:
	}
	defer func() { a.connectGate <- struct{}{} }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := a.sessionState.prepareConnect(a.wa.IsConnected); err != nil {
		return err
	}
	if err := a.attachStandalone(ctx); err != nil {
		return err
	}
	if err := a.wa.Connect(ctx, wa.ConnectOptions{
		AllowQR:  allowQR,
		OnQRCode: qrWriter,
	}); err != nil {
		return err
	}
	return a.sessionState.waitForLogin(ctx)
}
