package user

import (
	"context"
	"time"

	"github.com/woogles-io/liwords/pkg/entity"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	ms "github.com/woogles-io/liwords/rpc/api/proto/mod_service"
	upb "github.com/woogles-io/liwords/rpc/api/proto/user_service"
)

// Store is an interface that user stores should implement.
type Store interface {
	Get(ctx context.Context, username string) (*entity.User, error)
	GetByUUID(ctx context.Context, uuid string) (*entity.User, error)
	GetByEmail(ctx context.Context, email string) (*entity.User, error)
	GetByAPIKey(ctx context.Context, apiKey string) (*entity.User, error)
	GetByVerificationToken(ctx context.Context, token string) (*entity.User, error)
	// Username by UUID. Good for fast lookups.
	Username(ctx context.Context, uuid string) (string, error)
	// IsBot reports whether the user with this UUID is a bot, without
	// loading the profile.
	IsBot(ctx context.Context, uuid string) (bool, error)
	New(ctx context.Context, user *entity.User) error
	SetPassword(ctx context.Context, uuid string, hashpass string) error
	SetEmailVerified(ctx context.Context, uuid string, verified bool) error
	UpdateVerificationToken(ctx context.Context, uuid string, token string, expiresAt time.Time) error
	SetAvatarUrl(ctx context.Context, uuid string, avatarUrl string) error
	GetBriefProfiles(ctx context.Context, uuids []string) (map[string]*upb.BriefProfile, error)
	// SetPersonalInfo sets everything in the personal info but the email.
	SetPersonalInfo(ctx context.Context, uuid string, firstName string, lastName string, birthDate string, countryCode string, about string) error
	// ChangeEmail sets a user's email and records the change, made by the
	// user with the UUID changedBy, in one transaction. It returns
	// ErrEmailTaken if another account has the address.
	ChangeEmail(ctx context.Context, uuid string, email string, changedBy string) error
	// RequestEmailChange keeps an email change the user asked for, under a
	// token sent to the new address, until expiresAt. It replaces any change
	// the user was already waiting on.
	RequestEmailChange(ctx context.Context, uuid string, email string, token string, expiresAt time.Time) error
	// ConfirmEmailChange makes the pending change with the token, as the
	// user's own, if check allows the new email, and returns the change.
	ConfirmEmailChange(ctx context.Context, token string, check func(uuid string, email string) error) (EmailChange, error)
	// IsEmailOfSuspendedAccount reports whether the address is the current or
	// a past email of an account that someone other than its owner suspended.
	IsEmailOfSuspendedAccount(ctx context.Context, email string) (bool, error)
	// IsEmailKeyTaken reports whether an account other than the one with the
	// given UUID has an email reaching the same inbox, ignoring case and a
	// +tag. The UUID is empty for a new account.
	IsEmailKeyTaken(ctx context.Context, uuid string, email string) (bool, error)
	// UpdateRatings and UpdateStats change both players' ratings or profile
	// stats in a variant from their current ones, with both profiles locked,
	// so that concurrent updates for a player don't undo each other. The
	// function gets the current values (nil if none yet) and returns the new.
	// UpdateRatings leaves a player's rating as it is if rate returns no After
	// for them. Given a record, it also writes each change to the ratings
	// outbox, in the same transaction, for the rating history.
	UpdateRatings(ctx context.Context, p0uuid string, p1uuid string, variant entity.VariantKey,
		record *entity.RatingRecord, rate func(r0, r1 *entity.SingleRating) (entity.RatedGame, error)) error
	UpdateStats(ctx context.Context, p0uuid string, p1uuid string, variant entity.VariantKey,
		add func(s0, s1 *entity.Stats) (*entity.Stats, *entity.Stats, error)) error
	// GetProfileStats returns all of the user's profile stats, which the
	// lookups above leave out.
	GetProfileStats(ctx context.Context, uuid string) (entity.ProfileStats, error)
	// GetProfileVariantStats returns the user's profile stats for one
	// variant, or nil if they have none for it yet.
	GetProfileVariantStats(ctx context.Context, uuid string, variant entity.VariantKey) (*entity.Stats, error)
	SetNotoriety(ctx context.Context, uuid string, notoriety int) error
	// SetRegistrationClient records the IP and client ID an account was created from.
	SetRegistrationClient(ctx context.Context, uuid string, ip string, clientID string) error
	// RecordClient records that the user was seen from the given IP and client ID.
	RecordClient(ctx context.Context, uuid string, ip string, clientID string) error
	// PruneClients deletes client records not seen since before the cutoff.
	PruneClients(ctx context.Context, cutoff time.Time) (int64, error)
	ResetRatings(ctx context.Context, uuid string) error
	ResetStats(ctx context.Context, uuid string) error
	ResetPersonalInfo(ctx context.Context, uuid string) error
	GetBot(ctx context.Context, botType macondopb.BotRequest_BotCode) (*entity.User, error)

	AddFollower(ctx context.Context, targetUser, follower uint) error
	RemoveFollower(ctx context.Context, targetUser, follower uint) error
	// GetFollows gets all the users that the passed-in DB ID is following.
	GetFollows(ctx context.Context, uid uint) ([]*entity.User, error)
	// GetFollowedBy gets all the users that are following the passed-in user DB ID.
	GetFollowedBy(ctx context.Context, uid uint) ([]*entity.User, error)
	// IsFollowing checks if followerID is following userID.
	IsFollowing(ctx context.Context, followerID, userID uint) (bool, error)

	AddBlock(ctx context.Context, targetUser, blocker uint) error
	RemoveBlock(ctx context.Context, targetUser, blocker uint) error
	// GetBlocks gets all the users that the passed-in DB ID is blocking
	GetBlocks(ctx context.Context, uid uint) ([]*entity.User, error)
	GetBlockedBy(ctx context.Context, uid uint) ([]*entity.User, error)
	GetFullBlocks(ctx context.Context, uid uint) ([]*entity.User, error)

	UsersByPrefix(ctx context.Context, prefix string) ([]*upb.BasicUser, error)
	CachedCount(ctx context.Context) int

	GetAPIKey(ctx context.Context, uuid string) (string, error)
	ResetAPIKey(ctx context.Context, uuid string) (string, error)
	GetActions(ctx context.Context, userUUID string) (map[string]*ms.ModAction, error)
	GetActionsBatch(ctx context.Context, userUUIDs []string) (map[string]map[string]*ms.ModAction, error)
	GetActionHistory(ctx context.Context, userUUID string) ([]*ms.ModAction, error)
	ApplyActions(ctx context.Context, actions []*ms.ModAction) error
	RemoveActions(ctx context.Context, actions []*ms.ModAction) error
}

// PresenceStore stores user presence. Since it is meant to be easily user-visible,
// we deal with unique usernames in addition to UUIDs.
// Presence applies to chat channels, as well as an overall site-wide presence.
// For example, we'd like to see who's online, as well as who's in our given channel
// (i.e. who's watching a certain game with us?)
type PresenceStore interface {
	// SetPresence sets the presence. If channel is the string NULL this is
	// equivalent to saying the user logged off.
	SetPresence(ctx context.Context, uuid, username string, anon bool, channel string, connID string) ([]string, []string, error)
	ClearPresence(ctx context.Context, uuid, username string, anon bool, connID string) ([]string, []string, []string, error)
	GetPresence(ctx context.Context, uuid string) ([]string, error)
	// RenewPresence prevents the presence store from expiring the relevant keys.
	// Basically, we're telling the presence store "this user and connection are still here".
	// Otherwise, missing a few of these events will destroy the relevant presences.
	// Given the connection's channels, it also puts back missing entries and
	// returns those channels as the third list.
	RenewPresence(ctx context.Context, uuid, username string, anon bool, connID string,
		channels []string) ([]string, []string, []string, error)

	CountInChannel(ctx context.Context, channel string) (int, error)
	GetInChannel(ctx context.Context, channel string) ([]*entity.User, error)

	SetEventChan(chan *entity.EventWrapper)
	EventChan() chan *entity.EventWrapper

	BatchGetChannels(ctx context.Context, uuids []string) ([][]string, error)
	UpdateFollower(ctx context.Context, followee, follower *entity.User, following bool) error
	UpdateActiveGame(ctx context.Context, activeGameEntry *pb.ActiveGameEntry) ([][][]string, error)
}

// ChatStore stores chat messages and how far each user has read. Message
// IDs sort by time.
type ChatStore interface {
	// AddChat stores a message. A regulated message is refused if it comes
	// too soon after, or repeats, the sender's previous regulated message.
	// senderUID is "" for lines the server posts.
	AddChat(ctx context.Context, senderUsername, senderUID, msg, channel string, regulateChat bool) (*pb.ChatMessage, error)
	// OldChats returns the channel's newest n messages, oldest first.
	OldChats(ctx context.Context, channel string, n int) ([]*pb.ChatMessage, error)
	// History returns a page of the channel's messages; see ChatQuery.
	History(ctx context.Context, channel string, q ChatQuery) (*ChatPage, error)
	// Containing returns a page of the channel's messages that hold text, in
	// any case: the newest, or those older than before, oldest first.
	Containing(ctx context.Context, channel, text, before string) (*ChatPage, error)
	// LatestChannels returns up to count of the user's private chats, most
	// recent first: those whose newest message is older than before, if it
	// isn't "". The first page (no before) also lists all unread ones.
	LatestChannels(ctx context.Context, count int, before, uid string) (*upb.ActiveChatChannels, error)

	// MarkRead moves the user's read position in the channel forward to
	// msgID. It never moves it back.
	MarkRead(ctx context.Context, uid, channel, msgID string) error
	// LastRead returns the newest message the user has read in the channel,
	// or "".
	// LastRead is the newest message uid has read in channel ("" if none),
	// and whether uid is a member of it (a private chat).
	LastRead(ctx context.Context, uid, channel string) (lastRead string, member bool, err error)

	GetChat(ctx context.Context, channel string, msgID string) (*pb.ChatMessage, error)
	// DeleteChat removes a message; deletedBy is the moderator's UUID.
	DeleteChat(ctx context.Context, channel, msgID, deletedBy string) error
	ScanChannels(ctx context.Context, cursor, prefix string, count int) ([]string, string, error)
	SetEventChan(chan *entity.EventWrapper)
	EventChan() chan *entity.EventWrapper
}

// A ChatQuery picks a page of a channel's history. With no cursor, it is
// the newest Limit messages; set at most one of Before, After and Around
// (message IDs).
type ChatQuery struct {
	Before string // messages older than this one
	After  string // messages newer than this one
	Around string // this message, with up to Limit/2 older and the rest newer
	// The channel's first Limit messages, if no cursor is given.
	FromStart bool
	Limit     int
}

// A ChatPage is a page of a channel's history, oldest first.
type ChatPage struct {
	Messages []*pb.ChatMessage
	// Whether the channel has messages before the first or after the last.
	HasOlder, HasNewer bool
}
