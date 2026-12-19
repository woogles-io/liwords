package user

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/matryer/is"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/types/known/timestamppb"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	commontest "github.com/woogles-io/liwords/pkg/common"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/glicko"
	"github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/rpc/api/proto/mod_service"
	"github.com/woogles-io/liwords/rpc/api/proto/user_service"
)

var pkg = "user"

func recreateDB() (*DBStore, *pgxpool.Pool, context.Context) {
	err := common.RecreateTestDB(pkg)
	if err != nil {
		panic(err)
	}

	pool, err := common.OpenTestingDB(pkg)
	if err != nil {
		panic(err)
	}

	// Create a user table. Initialize the user store.
	ustore, err := NewDBStore(pool)
	if err != nil {
		log.Fatal().Err(err).Msg("error")
	}

	// Insert a couple of users into the table.
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	// Insert some dummy profiles into the database so that
	// user_id != id for profiles
	for i := 1; i <= 10; i++ {
		createDummyProfile(ctx, pool, 1)
	}

	for _, u := range []*entity.User{
		{Username: "cesar", Email: "cesar@woogles.io", UUID: "mozEwaVMvTfUA2oxZfYN8k"},
		{Username: "mina", Email: "mina@gmail.com", UUID: "iW7AaqNJDuaxgcYnrFfcJF"},
		{Username: "jesse", Email: "jesse@woogles.io", UUID: "3xpEkpRAy3AizbVmDg3kdi"},
		{Username: "HastyBot", Email: "hastybot@woogles.io", UUID: "hasty_bot_uuid", IsBot: true, Profile: &entity.Profile{BirthDate: "1400-01-01"}},
		{Username: "adult", Email: "adult@woogles.io", UUID: "adult_uuid", Profile: &entity.Profile{AvatarUrl: "adult_avatar_url", BirthDate: "1900-01-01", FirstName: "vincent", LastName: "adultman"}},
		{Username: "child", Email: "child@woogles.io", UUID: "child_uuid", Profile: &entity.Profile{AvatarUrl: "child_avatar_url", BirthDate: "2015-01-01", LastName: "kid"}},
		{Username: "winter", Email: "winter@woogles.io", UUID: "winter_uuid", Profile: &entity.Profile{AvatarUrl: "winter_avatar_url", BirthDate: "1972-03-20", FirstName: "winter"}},
		{Username: "smith", Email: "smith@woogles.io", UUID: "smith_uuid", Profile: &entity.Profile{AvatarUrl: "smith_avatar_url", BirthDate: "1950-07-08", LastName: "smith"}},
		{Username: "noprofile", Email: "noprofile@woogles.io", UUID: "noprofile_uuid", Profile: &entity.Profile{}},
		{Username: "mo", Email: "mo@woogles.io", UUID: "mo_uuid"},
		{Username: "mod", Email: "mod@woogles.io", UUID: "mod_uuid"},
		{Username: "mot", Email: "mot@woogles.io", UUID: "mot_uuid"},
		{Username: "mode", Email: "mode@woogles.io", UUID: "mode_uuid", IsBot: true},
		{Username: "moder", Email: "moder@woogles.io", UUID: "moder_uuid"},
		{Username: "modern", Email: "modern@woogles.io", UUID: "modern_uuid"},
		{Username: "moderne", Email: "moderne@woogles.io", UUID: "moderne_uuid"},
		{Username: "moderns", Email: "moderns@woogles.io", UUID: "moderns_uuid"},
		{Username: "modernes", Email: "modernes@woogles.io", UUID: "modernes_uuid"},
		{Username: "modernest", Email: "modernest@woogles.io", UUID: "modernest_uuid"},
	} {
		err = ustore.New(context.Background(), u)
		if err != nil {
			log.Fatal().Err(err).Msg("error")
		}
	}

	futureEndTime := timestamppb.New(time.Now().Add(10000))
	err = ustore.ApplyActions(ctx, []*mod_service.ModAction{{UserId: "mod_uuid", Type: mod_service.ModActionType_SUSPEND_ACCOUNT, EndTime: futureEndTime}})
	if err != nil {
		panic(err)
	}

	err = ustore.ApplyActions(ctx, []*mod_service.ModAction{{UserId: "moder_uuid", Type: mod_service.ModActionType_SUSPEND_GAMES}})
	if err != nil {
		panic(err)
	}

	err = ustore.ApplyActions(ctx, []*mod_service.ModAction{{UserId: "modern_uuid", Type: mod_service.ModActionType_SUSPEND_ACCOUNT}})
	if err != nil {
		panic(err)
	}
	err = ustore.RemoveActions(ctx, []*mod_service.ModAction{{UserId: "modern_uuid", Type: mod_service.ModActionType_SUSPEND_ACCOUNT}})
	if err != nil {
		panic(err)
	}

	err = ustore.ApplyActions(ctx, []*mod_service.ModAction{{UserId: "modernes_uuid", Type: mod_service.ModActionType_SUSPEND_ACCOUNT}})
	if err != nil {
		panic(err)
	}

	return ustore, pool, ctx
}

func TestMain(m *testing.M) {
	code := m.Run()
	os.Exit(code)
}

func TestGet(t *testing.T) {
	is := is.New(t)
	ustore, pool, ctx := recreateDB()

	cesarByUsername, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)

	cesarByUUID, err := ustore.GetByUUID(ctx, cesarByUsername.UUID)
	is.NoErr(err)
	is.Equal(cesarByUsername.UUID, cesarByUUID.UUID)

	cesarByEmail, err := ustore.GetByEmail(ctx, cesarByUsername.Email)
	is.NoErr(err)
	is.Equal(cesarByUsername.UUID, cesarByEmail.UUID)

	apiKey := "somekey"
	err = common.UpdateTableByUUID(ctx, pool, "users", cesarByUsername.UUID, []string{"api_key"}, []interface{}{apiKey})
	is.NoErr(err)

	cesarByAPIKey, err := ustore.GetByAPIKey(ctx, apiKey)
	is.NoErr(err)
	is.Equal(cesarByUsername.UUID, cesarByAPIKey.UUID)

	profileUUIDs := []string{"hasty_bot_uuid", "adult_uuid", "child_uuid", "winter_uuid", "smith_uuid", "noprofile_uuid"}
	profiles, err := ustore.GetBriefProfiles(ctx, profileUUIDs)
	is.NoErr(err)
	is.Equal(profiles["hasty_bot_uuid"].AvatarUrl, "https://woogles-prod-assets.s3.amazonaws.com/macondog.png")
	is.Equal(profiles["hasty_bot_uuid"].FullName, "")
	is.Equal(profiles["adult_uuid"].AvatarUrl, "adult_avatar_url")
	is.Equal(profiles["adult_uuid"].FullName, "vincent adultman")
	is.Equal(profiles["child_uuid"].AvatarUrl, "")
	is.Equal(profiles["child_uuid"].FullName, "")
	is.Equal(profiles["winter_uuid"].AvatarUrl, "winter_avatar_url")
	is.Equal(profiles["winter_uuid"].FullName, "winter")
	is.Equal(profiles["smith_uuid"].AvatarUrl, "smith_avatar_url")
	is.Equal(profiles["smith_uuid"].FullName, "smith")
	is.Equal(profiles["noprofile_uuid"].Username, "noprofile")
	is.Equal(profiles["noprofile_uuid"].FullName, "")
	is.Equal(profiles["noprofile_uuid"].CountryCode, "")
	is.Equal(profiles["noprofile_uuid"].AvatarUrl, "")

	bot, err := ustore.GetBot(ctx, macondopb.BotRequest_HASTY_BOT)
	is.NoErr(err)
	is.Equal(bot.Username, botNames[macondopb.BotRequest_HASTY_BOT])

	// This bot will not be found, so GetBot should pick a random bot
	// Since there is only one bot in the db, it will pick that bot,
	// which is HastyBot.
	bot, err = ustore.GetBot(ctx, macondopb.BotRequest_LEVEL2_COMMON_WORD_BOT)
	is.NoErr(err)
	is.True(bot.Username == botNames[macondopb.BotRequest_HASTY_BOT] || bot.Username == "mode")

	// GetModList
	// modList, err := ustore.GetModList(ctx)
	// is.NoErr(err)
	// sort.Strings(modList.AdminUserIds)
	// sort.Strings(modList.ModUserIds)
	// is.Equal(modList.AdminUserIds, []string{"adult_uuid", "smith_uuid"})
	// is.Equal(modList.ModUserIds, []string{"adult_uuid", "winter_uuid"})
	ustore.Disconnect()
}

func TestGetNullValues(t *testing.T) {
	is := is.New(t)
	ustore, pool, ctx := recreateDB()

	cesarByUsername, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)

	setNullValues(ctx, pool, cesarByUsername.UUID)

	cesarByUsername, err = ustore.Get(ctx, "cesar")
	is.NoErr(err)

	cesarByUUID, err := ustore.GetByUUID(ctx, cesarByUsername.UUID)
	is.NoErr(err)
	is.Equal(cesarByUsername.UUID, cesarByUUID.UUID)

	cesarEmail := "cesar@woogles.io"
	err = common.UpdateTableByUUID(ctx, pool, "users", cesarByUsername.UUID, []string{"email"}, []interface{}{cesarEmail})
	is.NoErr(err)

	cesarByEmail, err := ustore.GetByEmail(ctx, cesarEmail)
	is.NoErr(err)
	is.Equal(cesarByUsername.UUID, cesarByEmail.UUID)

	apiKey := "somekey"
	err = common.UpdateTableByUUID(ctx, pool, "users", cesarByUsername.UUID, []string{"api_key"}, []interface{}{apiKey})
	is.NoErr(err)

	cesarByAPIKey, err := ustore.GetByAPIKey(ctx, apiKey)
	is.NoErr(err)
	is.Equal(cesarByUsername.UUID, cesarByAPIKey.UUID)

	profileUUIDs := []string{cesarByUsername.UUID}
	profiles, err := ustore.GetBriefProfiles(ctx, profileUUIDs)
	is.NoErr(err)
	is.Equal(profiles[cesarByUsername.UUID].Username, "cesar")
	is.Equal(profiles[cesarByUsername.UUID].FullName, "")
	is.Equal(profiles[cesarByUsername.UUID].CountryCode, "")
	is.Equal(profiles[cesarByUsername.UUID].AvatarUrl, "")

	// GetModList
	// modList, err := ustore.GetModList(ctx)
	// is.NoErr(err)
	// sort.Strings(modList.AdminUserIds)
	// sort.Strings(modList.ModUserIds)
	// is.Equal(modList.AdminUserIds, []string{"adult_uuid", cesarByUsername.UUID, "smith_uuid"})
	// is.Equal(modList.ModUserIds, []string{"adult_uuid", "winter_uuid"})
	ustore.Disconnect()
}

func TestSet(t *testing.T) {
	is := is.New(t)
	ustore, pool, ctx := recreateDB()

	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)

	newNotoriety := 7
	err = ustore.SetNotoriety(ctx, cesar.UUID, newNotoriety)
	is.NoErr(err)
	cesar, err = ustore.Get(ctx, "cesar")
	is.NoErr(err)
	is.Equal(cesar.Notoriety, newNotoriety)

	newPassword := "newpassword"
	err = ustore.SetPassword(ctx, cesar.UUID, newPassword)
	is.NoErr(err)
	cesar, err = ustore.Get(ctx, "cesar")
	is.NoErr(err)
	is.Equal(cesar.Password, newPassword)

	newAvatarURL := "newavatarurl"
	err = ustore.SetAvatarUrl(ctx, cesar.UUID, newAvatarURL)
	is.NoErr(err)
	cesar, err = ustore.Get(ctx, "cesar")
	is.NoErr(err)
	is.Equal(cesar.AvatarUrl(), newAvatarURL)

	newEmail := "cesar@wolges.io"
	newLastName := "del lunar"
	newAbout := "manegar of wolges"
	err = ustore.ChangeEmail(ctx, cesar.UUID, newEmail, cesar.UUID)
	is.NoErr(err)
	err = ustore.SetPersonalInfo(ctx, cesar.UUID, "", newLastName, "", "", newAbout)
	is.NoErr(err)
	cesar, err = ustore.Get(ctx, "cesar")
	is.NoErr(err)
	is.Equal(cesar.Email, newEmail)
	is.Equal(cesar.Profile.FirstName, "")
	is.Equal(cesar.Profile.LastName, newLastName)
	is.Equal(cesar.Profile.CountryCode, "")
	is.Equal(cesar.Profile.About, newAbout)

	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	variantKey := "burrito"
	newCesarRating := 500.0
	newCesarSingleRating := &entity.SingleRating{
		Rating:            newCesarRating,
		RatingDeviation:   350.0,
		Volatility:        0.06,
		LastGameTimestamp: 0,
	}
	newMinaRating := 3000.0
	newMinaSingleRating := &entity.SingleRating{
		Rating:            newMinaRating,
		RatingDeviation:   20.0,
		Volatility:        0.06,
		LastGameTimestamp: 0,
	}
	err = ustore.UpdateRatings(ctx, cesar.UUID, mina.UUID, entity.VariantKey(variantKey), nil,
		func(_, _ *entity.SingleRating) (entity.RatedGame, error) {
			return entity.RatedGame{After: [2]*entity.SingleRating{newCesarSingleRating, newMinaSingleRating}}, nil
		})
	is.NoErr(err)
	mina, err = ustore.Get(ctx, "mina")
	is.NoErr(err)

	cesarDBID, err := common.GetUserDBIDByUUID(ctx, pool, cesar.UUID)
	is.NoErr(err)
	minaDBID, err := common.GetUserDBIDByUUID(ctx, pool, mina.UUID)
	is.NoErr(err)
	actualCesarRating, err := common.GetUserRatingWithPool(ctx, pool, cesarDBID, entity.VariantKey(variantKey))
	is.NoErr(err)
	is.True(commontest.WithinEpsilon(newCesarRating, actualCesarRating.Rating))
	actualMinaRating, err := common.GetUserRatingWithPool(ctx, pool, minaDBID, entity.VariantKey(variantKey))
	is.NoErr(err)
	is.True(commontest.WithinEpsilon(newMinaRating, actualMinaRating.Rating))

	// stats

	newCesarStats := &entity.Stats{
		PlayerOneId: "cesar",
	}
	newMinaStats := &entity.Stats{
		PlayerOneId: "mina",
	}
	err = ustore.UpdateStats(ctx, cesar.UUID, mina.UUID, entity.VariantKey(variantKey),
		func(_, _ *entity.Stats) (*entity.Stats, *entity.Stats, error) {
			return newCesarStats, newMinaStats, nil
		})
	is.NoErr(err)
	mina, err = ustore.Get(ctx, "mina")
	is.NoErr(err)

	actualCesarStats, err := common.GetUserStatsWithPool(ctx, pool, cesarDBID, entity.VariantKey(variantKey))
	is.NoErr(err)
	is.Equal(newCesarStats.PlayerOneId, actualCesarStats.PlayerOneId)
	actualMinaStats, err := common.GetUserStatsWithPool(ctx, pool, minaDBID, entity.VariantKey(variantKey))
	is.NoErr(err)
	is.Equal(newMinaStats.PlayerOneId, actualMinaStats.PlayerOneId)

	err = ustore.ResetStats(ctx, cesar.UUID)
	is.NoErr(err)
	actualCesarStats, err = common.GetUserStatsWithPool(ctx, pool, cesarDBID, entity.VariantKey(variantKey))
	is.NoErr(err)
	is.Equal(actualCesarStats.PlayerOneId, "")

	err = ustore.ResetRatings(ctx, cesar.UUID)
	is.NoErr(err)
	actualCesarRating, err = common.GetUserRatingWithPool(ctx, pool, cesarDBID, entity.VariantKey(variantKey))
	is.NoErr(err)
	is.True(commontest.WithinEpsilon(actualCesarRating.Rating, float64(glicko.InitialRating)))

	err = ustore.ResetStatsAndRatings(ctx, mina.UUID)
	is.NoErr(err)
	actualMinaStats, err = common.GetUserStatsWithPool(ctx, pool, minaDBID, entity.VariantKey(variantKey))
	is.NoErr(err)
	is.Equal(actualMinaStats.PlayerOneId, "")
	actualMinaRating, err = common.GetUserRatingWithPool(ctx, pool, minaDBID, entity.VariantKey(variantKey))
	is.NoErr(err)
	is.True(commontest.WithinEpsilon(actualMinaRating.Rating, float64(glicko.InitialRating)))

	err = ustore.ResetPersonalInfo(ctx, cesar.UUID)
	is.NoErr(err)
	cesar, err = ustore.Get(ctx, "cesar")
	is.NoErr(err)
	is.Equal(cesar.Email, "cesar@wolges.io")
	is.Equal(cesar.Profile.FirstName, "")
	is.Equal(cesar.Profile.LastName, "")
	is.Equal(cesar.Profile.CountryCode, "")
	is.Equal(cesar.Profile.About, "")
	is.Equal(cesar.Profile.Title, "")
	ustore.Disconnect()
}

func TestMisc(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()

	users, err := ustore.UsersByPrefix(ctx, "m")
	is.NoErr(err)
	usernames := getUsernamesFromBasicUsers(users)
	sort.Strings(usernames)
	is.Equal(usernames, []string{"mina", "mo", "mod", "moder", "modern", "moderne", "modernest", "moderns", "mot"})

	users, err = ustore.UsersByPrefix(ctx, "mo")
	is.NoErr(err)
	usernames = getUsernamesFromBasicUsers(users)
	sort.Strings(usernames)
	is.Equal(usernames, []string{"mo", "mod", "moder", "modern", "moderne", "modernest", "moderns", "mot"})

	users, err = ustore.UsersByPrefix(ctx, "mod")
	is.NoErr(err)
	usernames = getUsernamesFromBasicUsers(users)
	sort.Strings(usernames)
	is.Equal(usernames, []string{"mod", "moder", "modern", "moderne", "modernest", "moderns"})

	users, err = ustore.UsersByPrefix(ctx, "mode")
	is.NoErr(err)
	usernames = getUsernamesFromBasicUsers(users)
	sort.Strings(usernames)
	is.Equal(usernames, []string{"moder", "modern", "moderne", "modernest", "moderns"})

	users, err = ustore.UsersByPrefix(ctx, "moder")
	is.NoErr(err)
	usernames = getUsernamesFromBasicUsers(users)
	sort.Strings(usernames)
	is.Equal(usernames, []string{"moder", "modern", "moderne", "modernest", "moderns"})

	users, err = ustore.UsersByPrefix(ctx, "modern")
	is.NoErr(err)
	usernames = getUsernamesFromBasicUsers(users)
	sort.Strings(usernames)
	is.Equal(usernames, []string{"modern", "moderne", "modernest", "moderns"})

	users, err = ustore.UsersByPrefix(ctx, "moderne")
	is.NoErr(err)
	usernames = getUsernamesFromBasicUsers(users)
	sort.Strings(usernames)
	is.Equal(usernames, []string{"moderne", "modernest"})

	users, err = ustore.UsersByPrefix(ctx, "modernes")
	is.NoErr(err)
	usernames = getUsernamesFromBasicUsers(users)
	sort.Strings(usernames)
	is.Equal(usernames, []string{"modernest"})

	users, err = ustore.UsersByPrefix(ctx, "modernest")
	is.NoErr(err)
	usernames = getUsernamesFromBasicUsers(users)
	sort.Strings(usernames)
	is.Equal(usernames, []string{"modernest"})

	users, err = ustore.UsersByPrefix(ctx, "modernist")
	is.NoErr(err)
	is.Equal(len(users), 0)

	// Every user would match an empty prefix; return none rather than all.
	users, err = ustore.UsersByPrefix(ctx, "")
	is.NoErr(err)
	is.Equal(len(users), 0)

	// ListAllIDs
	allUsers, err := ustore.ListAllIDs(ctx)
	is.NoErr(err)
	is.Equal(len(allUsers), 19)

	winterUsername, err := ustore.Username(ctx, "winter_uuid")
	is.NoErr(err)
	is.Equal(winterUsername, "winter")

	count, err := ustore.Count(ctx)
	is.NoErr(err)
	is.Equal(count, int64(19))
	ustore.Disconnect()
}

// The prefix is matched as a byte range, not with LIKE: "_" is an ordinary
// character, case is ignored, non-ASCII names match, and the answer is capped
// and comes back in order.
func TestUsersByPrefixMatching(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()
	defer ustore.Disconnect()

	for _, name := range []string{"Snake_Case", "snakeXcase", "ÉclairFan", "éclat"} {
		is.NoErr(ustore.New(ctx, &entity.User{Username: name, Email: name + "@woogles.io", UUID: name + "_uuid"}))
	}

	users, err := ustore.UsersByPrefix(ctx, "snake_")
	is.NoErr(err)
	is.Equal(getUsernamesFromBasicUsers(users), []string{"Snake_Case"})

	users, err = ustore.UsersByPrefix(ctx, "SNAKE")
	is.NoErr(err)
	is.Equal(getUsernamesFromBasicUsers(users), []string{"Snake_Case", "snakeXcase"})

	users, err = ustore.UsersByPrefix(ctx, "Écl")
	is.NoErr(err)
	is.Equal(getUsernamesFromBasicUsers(users), []string{"ÉclairFan", "éclat"})

	for i := 0; i < maxPrefixResults+5; i++ {
		name := fmt.Sprintf("bulk%03d", i)
		is.NoErr(ustore.New(ctx, &entity.User{Username: name, Email: name + "@woogles.io", UUID: name + "_uuid"}))
	}
	users, err = ustore.UsersByPrefix(ctx, "bulk")
	is.NoErr(err)
	is.Equal(len(users), maxPrefixResults)
	is.Equal(users[0].Username, "bulk000")
	is.Equal(users[maxPrefixResults-1].Username, fmt.Sprintf("bulk%03d", maxPrefixResults-1))
}

func TestBlocks(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()

	adult, err := ustore.Get(ctx, "adult")
	is.NoErr(err)
	smith, err := ustore.Get(ctx, "smith")
	is.NoErr(err)
	winter, err := ustore.Get(ctx, "winter")
	is.NoErr(err)

	is.NoErr(ustore.AddBlock(ctx, adult.ID, smith.ID))
	is.NoErr(ustore.AddBlock(ctx, winter.ID, smith.ID))
	is.NoErr(ustore.AddBlock(ctx, adult.ID, winter.ID))

	// Try to add a block that already exists
	err = ustore.AddBlock(ctx, winter.ID, smith.ID)
	is.True(err != nil)

	blocked, err := ustore.GetBlocks(ctx, adult.ID)
	is.NoErr(err)
	is.Equal(blocked, []*entity.User{})

	blocked, err = ustore.GetBlocks(ctx, smith.ID)
	is.NoErr(err)
	sortUsers(blocked)
	is.Equal(blocked, []*entity.User{
		{Username: "adult", UUID: "adult_uuid"},
		{Username: "winter", UUID: "winter_uuid"},
	})

	blocked, err = ustore.GetBlockedBy(ctx, smith.ID)
	is.NoErr(err)
	is.Equal(blocked, []*entity.User{})

	blocked, err = ustore.GetBlockedBy(ctx, adult.ID)
	is.NoErr(err)
	sortUsers(blocked)
	is.Equal(blocked, []*entity.User{
		{Username: "smith", UUID: "smith_uuid"},
		{Username: "winter", UUID: "winter_uuid"},
	})

	blocked, err = ustore.GetFullBlocks(ctx, winter.ID)
	is.NoErr(err)
	sortUsers(blocked)
	is.Equal(blocked, []*entity.User{
		{Username: "adult", UUID: "adult_uuid"},
		{Username: "smith", UUID: "smith_uuid"},
	})

	blocked, err = ustore.GetFullBlocks(ctx, smith.ID)
	is.NoErr(err)
	sortUsers(blocked)
	is.Equal(blocked, []*entity.User{
		{Username: "adult", UUID: "adult_uuid"},
		{Username: "winter", UUID: "winter_uuid"},
	})

	blocked, err = ustore.GetFullBlocks(ctx, winter.ID)
	is.NoErr(err)
	sortUsers(blocked)
	is.Equal(blocked, []*entity.User{
		{Username: "adult", UUID: "adult_uuid"},
		{Username: "smith", UUID: "smith_uuid"},
	})

	err = ustore.AddBlock(ctx, smith.ID, adult.ID)
	is.NoErr(err)

	blocked, err = ustore.GetFullBlocks(ctx, adult.ID)
	is.NoErr(err)
	sortUsers(blocked)
	is.Equal(blocked, []*entity.User{
		{Username: "smith", UUID: "smith_uuid"},
		{Username: "winter", UUID: "winter_uuid"},
	})

	blocked, err = ustore.GetFullBlocks(ctx, smith.ID)
	is.NoErr(err)
	sortUsers(blocked)
	is.Equal(blocked, []*entity.User{
		{Username: "adult", UUID: "adult_uuid"},
		{Username: "winter", UUID: "winter_uuid"},
	})

	blocked, err = ustore.GetFullBlocks(ctx, winter.ID)
	is.NoErr(err)
	sortUsers(blocked)
	is.Equal(blocked, []*entity.User{
		{Username: "adult", UUID: "adult_uuid"},
		{Username: "smith", UUID: "smith_uuid"},
	})

	err = ustore.RemoveBlock(ctx, smith.ID, adult.ID)
	is.NoErr(err)
	err = ustore.RemoveBlock(ctx, winter.ID, smith.ID)
	is.NoErr(err)

	blocked, err = ustore.GetFullBlocks(ctx, adult.ID)
	is.NoErr(err)
	sortUsers(blocked)
	is.Equal(blocked, []*entity.User{
		{Username: "smith", UUID: "smith_uuid"},
		{Username: "winter", UUID: "winter_uuid"},
	})

	blocked, err = ustore.GetFullBlocks(ctx, smith.ID)
	is.NoErr(err)
	is.Equal(blocked, []*entity.User{{Username: "adult", UUID: "adult_uuid"}})

	blocked, err = ustore.GetFullBlocks(ctx, winter.ID)
	is.NoErr(err)
	is.Equal(blocked, []*entity.User{{Username: "adult", UUID: "adult_uuid"}})

	// Try to remove a block that does not exist
	err = ustore.RemoveBlock(ctx, smith.ID, adult.ID)
	is.True(err != nil)
	is.Equal(err.Error(), "block does not exist")
	ustore.Disconnect()
}

func TestAddFollower(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()

	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	jesse, err := ustore.Get(ctx, "jesse")
	is.NoErr(err)

	is.NoErr(ustore.AddFollower(ctx, cesar.ID, mina.ID))
	is.NoErr(ustore.AddFollower(ctx, jesse.ID, mina.ID))
	is.NoErr(ustore.AddFollower(ctx, cesar.ID, jesse.ID))

	followed, err := ustore.GetFollows(ctx, cesar.ID)
	is.NoErr(err)
	is.Equal(followed, []*entity.User{})

	followed, err = ustore.GetFollows(ctx, mina.ID)
	is.NoErr(err)
	sortUsers(followed)
	is.Equal(followed, []*entity.User{
		{Username: cesar.Username, UUID: cesar.UUID},
		{Username: jesse.Username, UUID: jesse.UUID},
	})

	followed, err = ustore.GetFollows(ctx, jesse.ID)
	is.NoErr(err)
	is.Equal(followed, []*entity.User{
		{Username: cesar.Username, UUID: cesar.UUID},
	})

	followed, err = ustore.GetFollowedBy(ctx, cesar.ID)
	is.NoErr(err)
	sortUsers(followed)
	is.Equal(followed, []*entity.User{
		{Username: jesse.Username, UUID: jesse.UUID},
		{Username: mina.Username, UUID: mina.UUID},
	})
	ustore.Disconnect()
}

func TestRemoveFollower(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()
	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	jesse, err := ustore.Get(ctx, "jesse")
	is.NoErr(err)

	is.NoErr(ustore.AddFollower(ctx, cesar.ID, mina.ID))
	is.NoErr(ustore.AddFollower(ctx, jesse.ID, mina.ID))
	is.NoErr(ustore.AddFollower(ctx, cesar.ID, jesse.ID))

	ustore.RemoveFollower(ctx, jesse.ID, mina.ID)

	followed, err := ustore.GetFollows(ctx, mina.ID)
	is.NoErr(err)
	is.Equal(followed, []*entity.User{
		{Username: "cesar", UUID: "mozEwaVMvTfUA2oxZfYN8k"},
	})

	ustore.Disconnect()
}

func TestAddDuplicateFollower(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()
	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	jesse, err := ustore.Get(ctx, "jesse")
	is.NoErr(err)

	is.NoErr(ustore.AddFollower(ctx, cesar.ID, mina.ID))
	is.NoErr(ustore.AddFollower(ctx, jesse.ID, mina.ID))
	is.NoErr(ustore.AddFollower(ctx, cesar.ID, jesse.ID))

	err = ustore.AddFollower(ctx, jesse.ID, mina.ID)
	is.True(err != nil)
	ustore.Disconnect()
}

func TestRemoveNonexistentFollower(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()
	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	jesse, err := ustore.Get(ctx, "jesse")
	is.NoErr(err)

	is.NoErr(ustore.AddFollower(ctx, cesar.ID, mina.ID))
	is.NoErr(ustore.AddFollower(ctx, jesse.ID, mina.ID))
	is.NoErr(ustore.AddFollower(ctx, cesar.ID, jesse.ID))

	err = ustore.RemoveFollower(ctx, jesse.ID, cesar.ID)
	is.NoErr(err)
	// Doesn't throw an error...

	ustore.Disconnect()
}

func setNullValues(ctx context.Context, pool *pgxpool.Pool, uuid string) {
	tx, err := pool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		panic(err)
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, `UPDATE users SET api_key = NULL, actions = NULL WHERE uuid = $1`, uuid)
	if err != nil {
		panic(err)
	}

	var id int32
	if err = tx.QueryRow(ctx, `SELECT id FROM users WHERE uuid = $1`, uuid).Scan(&id); err != nil {
		panic(err)
	}

	_, err = tx.Exec(ctx, `UPDATE profiles SET first_name = NULL, last_name = NULL, country_code = NULL, title = NULL, about = NULL, ratings = NULL, stats = NULL, avatar_url = NULL, birth_date = NULL WHERE id = $1`, id)
	if err != nil {
		panic(err)
	}

	if err := tx.Commit(ctx); err != nil {
		panic(err)
	}
}

func getUsernamesFromBasicUsers(basicUsers []*user_service.BasicUser) []string {
	s := make([]string, len(basicUsers))
	for idx, bs := range basicUsers {
		s[idx] = bs.Username
	}
	return s
}

func sortUsers(users []*entity.User) {
	sort.Slice(users, func(i, j int) bool {
		return users[i].Username < users[j].Username
	})
}

func createDummyProfile(ctx context.Context, pool *pgxpool.Pool, userId int) error {
	tx, err := pool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, `INSERT INTO profiles (user_id, first_name, ratings, stats, created_at, updated_at) VALUES ($1, $2, $3, $4, NOW(), NOW())`,
		userId, fmt.Sprintf("firstname-%d", userId), entity.Ratings{}, entity.ProfileStats{})
	if err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}

	return nil
}

func TestClientRecords(t *testing.T) {
	is := is.New(t)
	ustore, pool, ctx := recreateDB()
	defer ustore.Disconnect()
	const uuid = "mozEwaVMvTfUA2oxZfYN8k"

	count := func() int {
		var n int
		err := pool.QueryRow(ctx, `SELECT count(*) FROM user_clients uc JOIN users u ON u.id = uc.user_id WHERE u.uuid = $1`, uuid).Scan(&n)
		is.NoErr(err)
		return n
	}
	lastSeen := func(ip, cid string) time.Time {
		var ts time.Time
		err := pool.QueryRow(ctx, `SELECT uc.last_seen FROM user_clients uc JOIN users u ON u.id = uc.user_id
			WHERE u.uuid = $1 AND uc.ip = $2::inet AND uc.client_id = $3`, uuid, ip, cid).Scan(&ts)
		is.NoErr(err)
		return ts
	}

	is.NoErr(ustore.SetRegistrationClient(ctx, uuid, "203.0.113.7", "client-a"))
	var regIP, regCID string
	err := pool.QueryRow(ctx, `SELECT host(registration_ip), registration_client_id FROM users WHERE uuid = $1`, uuid).Scan(&regIP, &regCID)
	is.NoErr(err)
	is.Equal(regIP, "203.0.113.7")
	is.Equal(regCID, "client-a")

	// Repeat visits from the same IP and client collapse into one row, and
	// last_seen isn't rewritten within the hour.
	is.NoErr(ustore.RecordClient(ctx, uuid, "203.0.113.7", "client-a"))
	first := lastSeen("203.0.113.7", "client-a")
	is.NoErr(ustore.RecordClient(ctx, uuid, "203.0.113.7", "client-a"))
	is.Equal(count(), 1)
	is.True(lastSeen("203.0.113.7", "client-a").Equal(first))

	// A second device or address is a separate row; a missing client ID is allowed.
	is.NoErr(ustore.RecordClient(ctx, uuid, "198.51.100.9", "client-b"))
	is.NoErr(ustore.RecordClient(ctx, uuid, "2001:db8::1", ""))
	is.Equal(count(), 3)

	// Stale rows are refreshed on the next visit.
	_, err = pool.Exec(ctx, `UPDATE user_clients SET last_seen = now() - interval '2 hours' WHERE ip = '198.51.100.9'`)
	is.NoErr(err)
	is.NoErr(ustore.RecordClient(ctx, uuid, "198.51.100.9", "client-b"))
	is.True(time.Since(lastSeen("198.51.100.9", "client-b")) < time.Minute)

	// Pruning removes only rows last seen before the cutoff.
	_, err = pool.Exec(ctx, `UPDATE user_clients SET last_seen = now() - interval '200 days' WHERE ip = '2001:db8::1'`)
	is.NoErr(err)
	n, err := ustore.PruneClients(ctx, time.Now().Add(-180*24*time.Hour))
	is.NoErr(err)
	is.Equal(n, int64(1))
	is.Equal(count(), 2)
}

func TestLinkedAccounts(t *testing.T) {
	is := is.New(t)
	ustore, pool, ctx := recreateDB()
	defer ustore.Disconnect()
	q := models.New(pool)

	const (
		cesar = "mozEwaVMvTfUA2oxZfYN8k"
		mina  = "iW7AaqNJDuaxgcYnrFfcJF"
		jesse = "3xpEkpRAy3AizbVmDg3kdi"
	)
	// cesar and mina share a browser (on different networks); jesse registered
	// from cesar's IP. adult shares nothing.
	is.NoErr(ustore.RecordClient(ctx, cesar, "203.0.113.7", "browser-1"))
	is.NoErr(ustore.RecordClient(ctx, mina, "198.51.100.9", "browser-1"))
	is.NoErr(ustore.SetRegistrationClient(ctx, jesse, "203.0.113.7", "browser-2"))
	is.NoErr(ustore.RecordClient(ctx, "adult_uuid", "192.0.2.1", "browser-3"))

	var cesarID int32
	is.NoErr(pool.QueryRow(ctx, "SELECT id FROM users WHERE uuid = $1", cesar).Scan(&cesarID))

	rows, err := q.GetLinkedAccounts(ctx, cesarID)
	is.NoErr(err)
	got := map[string]string{}
	for _, r := range rows {
		got[r.Username+"/"+r.MatchedOn] = r.Value
		is.True(!r.Suspended)
	}
	is.Equal(got, map[string]string{
		"mina/client_id":        "browser-1",
		"jesse/registration_ip": "203.0.113.7",
	})

	clients, err := q.GetUserClients(ctx, cesarID)
	is.NoErr(err)
	is.Equal(len(clients), 1)
	is.Equal(clients[0].Ip, "203.0.113.7")
	is.Equal(clients[0].ClientID, "browser-1")
}

func TestGetUsersOnEmailDomains(t *testing.T) {
	is := is.New(t)
	ustore, pool, ctx := recreateDB()
	defer ustore.Disconnect()
	q := models.New(pool)

	joined := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, u := range []*entity.User{
		{Username: "drop1", Email: "drop1@mailinator.com", UUID: "drop1_uuid"},
		// A subdomain of a listed domain, in capitals.
		{Username: "drop2", Email: "Drop2@Inbox.MAILINATOR.com", UUID: "drop2_uuid"},
		{Username: "drop3", Email: "drop3@trashmail.de", UUID: "drop3_uuid"},
		// Only the end of the domain matches.
		{Username: "keep1", Email: "keep1@notmailinator.com", UUID: "keep1_uuid"},
		// The domain is what comes after the last @.
		{Username: "keep2", Email: "mailinator.com@gmail.com", UUID: "keep2_uuid"},
	} {
		is.NoErr(ustore.New(ctx, u))
		is.NoErr(common.UpdateTableByUUID(ctx, pool, "users", u.UUID,
			[]string{"created_at"}, []interface{}{joined.AddDate(0, i, 0)}))
	}

	rows, err := q.GetUsersOnEmailDomains(ctx, []string{"mailinator.com", "trashmail.de"})
	is.NoErr(err)
	usernames := []string{}
	for _, r := range rows {
		usernames = append(usernames, r.Username)
	}
	// Newest first.
	is.Equal(usernames, []string{"drop3", "drop2", "drop1"})

	// A bare top-level domain never matches, though every address here
	// ends in one.
	rows, err = q.GetUsersOnEmailDomains(ctx, []string{"com", "io", "de"})
	is.NoErr(err)
	is.Equal(len(rows), 0)
}

func TestProfileStats(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()
	defer ustore.Disconnect()

	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	variant := entity.VariantKey("burrito")
	is.NoErr(ustore.UpdateRatings(ctx, cesar.UUID, mina.UUID, variant, nil,
		func(_, _ *entity.SingleRating) (entity.RatedGame, error) {
			return entity.RatedGame{After: [2]*entity.SingleRating{&entity.SingleRating{Rating: 1700, RatingDeviation: 60, Volatility: 0.06}, &entity.SingleRating{Rating: 1500, RatingDeviation: 60, Volatility: 0.06}}}, nil
		}))
	is.NoErr(ustore.UpdateStats(ctx, cesar.UUID, mina.UUID, variant,
		func(_, _ *entity.Stats) (*entity.Stats, *entity.Stats, error) {
			return &entity.Stats{PlayerOneId: "cesar"}, &entity.Stats{PlayerOneId: "mina"}, nil
		}))

	// The lookups have the ratings; the stats are read on their own.
	u, err := ustore.GetByUUID(ctx, cesar.UUID)
	is.NoErr(err)
	is.True(commontest.WithinEpsilon(u.Profile.Ratings.Data[variant].Rating, 1700))
	users, err := ustore.GetByUUIDs(ctx, []string{cesar.UUID, mina.UUID, "nobody"})
	is.NoErr(err)
	is.Equal(len(users), 2)
	is.True(commontest.WithinEpsilon(users[mina.UUID].Profile.Ratings.Data[variant].Rating, 1500))

	all, err := ustore.GetProfileStats(ctx, cesar.UUID)
	is.NoErr(err)
	is.Equal(all.Data[variant].PlayerOneId, "cesar")
	_, err = ustore.GetProfileStats(ctx, "nobody")
	is.True(err != nil)

	// One variant's stats, nil for a variant with none.
	st, err := ustore.GetProfileVariantStats(ctx, mina.UUID, variant)
	is.NoErr(err)
	is.Equal(st.PlayerOneId, "mina")
	st, err = ustore.GetProfileVariantStats(ctx, mina.UUID, "taco")
	is.NoErr(err)
	is.True(st == nil)
	_, err = ustore.GetProfileVariantStats(ctx, "nobody", variant)
	is.True(err != nil)
}

// Updates for the same players, at once, all count: each waits for the one
// before and builds on its result, instead of reading the same old values and
// saving over each other.
func TestUpdatesForSamePlayersAllCount(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()
	defer ustore.Disconnect()
	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	variant := entity.VariantKey("burrito")

	games := func(st *entity.Stats) int {
		if st == nil || st.PlayerOneData["Games"] == nil {
			return 0
		}
		return st.PlayerOneData["Games"].Total
	}
	oneMore := func(st *entity.Stats) *entity.Stats {
		return &entity.Stats{PlayerOneData: map[string]*entity.StatItem{"Games": {Total: games(st) + 1}}}
	}
	rating := func(r *entity.SingleRating) float64 {
		if r == nil {
			return 0
		}
		return r.Rating
	}

	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := 0; i < n; i++ {
		wg.Add(2)
		// Half with the players one way round, half the other, as two
		// games between them could be.
		p0, p1 := cesar.UUID, mina.UUID
		if i%2 == 1 {
			p0, p1 = p1, p0
		}
		go func() {
			defer wg.Done()
			errs <- ustore.UpdateStats(ctx, p0, p1, variant,
				func(s0, s1 *entity.Stats) (*entity.Stats, *entity.Stats, error) {
					time.Sleep(time.Millisecond) // widen the window between read and save
					return oneMore(s0), oneMore(s1), nil
				})
		}()
		go func() {
			defer wg.Done()
			errs <- ustore.UpdateRatings(ctx, p0, p1, variant, nil,
				func(r0, r1 *entity.SingleRating) (entity.RatedGame, error) {
					time.Sleep(time.Millisecond)
					return entity.RatedGame{After: [2]*entity.SingleRating{&entity.SingleRating{Rating: rating(r0) + 1}, &entity.SingleRating{Rating: rating(r1) + 1}}}, nil
				})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		is.NoErr(err)
	}

	for _, uuid := range []string{cesar.UUID, mina.UUID} {
		st, err := ustore.GetProfileVariantStats(ctx, uuid, variant)
		is.NoErr(err)
		is.Equal(games(st), n)
		u, err := ustore.GetByUUID(ctx, uuid)
		is.NoErr(err)
		is.Equal(u.Profile.Ratings.Data[variant].Rating, float64(n))
	}
}

// An update waits while another for one of the same players is between
// reading and saving, then starts from what that one saved.
func TestUpdateWaitsForTheOneBefore(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()
	defer ustore.Disconnect()
	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	jesse, err := ustore.Get(ctx, "jesse")
	is.NoErr(err)
	variant := entity.VariantKey("burrito")
	r := func(v float64) *entity.SingleRating { return &entity.SingleRating{Rating: v} }

	inFirst := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- ustore.UpdateRatings(ctx, cesar.UUID, mina.UUID, variant, nil,
			func(r0, r1 *entity.SingleRating) (entity.RatedGame, error) {
				close(inFirst)
				<-release
				return entity.RatedGame{After: [2]*entity.SingleRating{r(1600), r(1400)}}, nil
			})
	}()
	<-inFirst

	// Mina's next game, against someone else, starts while the first is
	// still open.
	var sawMina *entity.SingleRating
	secondRan := make(chan struct{})
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- ustore.UpdateRatings(ctx, jesse.UUID, mina.UUID, variant, nil,
			func(r0, r1 *entity.SingleRating) (entity.RatedGame, error) {
				sawMina = r1
				close(secondRan)
				return entity.RatedGame{After: [2]*entity.SingleRating{r(1500), r(r1.Rating - 10)}}, nil
			})
	}()
	select {
	case <-secondRan:
		t.Fatal("the second update read Mina's rating while the first was still changing it")
	case <-time.After(300 * time.Millisecond):
	}

	close(release)
	is.NoErr(<-firstDone)
	is.NoErr(<-secondDone)
	is.Equal(sawMina.Rating, 1400.0)
	u, err := ustore.GetByUUID(ctx, mina.UUID)
	is.NoErr(err)
	is.Equal(u.Profile.Ratings.Data[variant].Rating, 1390.0)
}

// A nil rating from the rate function leaves that player's rating alone: the
// way a bot with a fixed rating is skipped.
func TestUpdateRatingsSkipsNil(t *testing.T) {
	is := is.New(t)
	ustore, _, ctx := recreateDB()
	defer ustore.Disconnect()

	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	variant := entity.VariantKey("NWL18.classic.regular")
	set := func(r0, r1 *entity.SingleRating) {
		is.NoErr(ustore.UpdateRatings(ctx, cesar.UUID, mina.UUID, variant, nil,
			func(_, _ *entity.SingleRating) (entity.RatedGame, error) {
				return entity.RatedGame{After: [2]*entity.SingleRating{r0, r1}}, nil
			}))
	}
	set(&entity.SingleRating{Rating: 1700, RatingDeviation: 60, Volatility: 0.06},
		&entity.SingleRating{Rating: 2050, RatingDeviation: 60, Volatility: 0.06})
	set(&entity.SingleRating{Rating: 1720, RatingDeviation: 60, Volatility: 0.06}, nil)

	users, err := ustore.GetByUUIDs(ctx, []string{cesar.UUID, mina.UUID})
	is.NoErr(err)
	is.True(commontest.WithinEpsilon(users[cesar.UUID].Profile.Ratings.Data[variant].Rating, 1720))
	is.True(commontest.WithinEpsilon(users[mina.UUID].Profile.Ratings.Data[variant].Rating, 2050))
}

// Given a record, a rating change goes to the ratings outbox in the same
// transaction: one row per player whose rating changed, none if rating
// fails, none without a record.
func TestUpdateRatingsWritesTheOutbox(t *testing.T) {
	is := is.New(t)
	ustore, pool, ctx := recreateDB()
	defer ustore.Disconnect()

	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	mina, err := ustore.Get(ctx, "mina")
	is.NoErr(err)
	variant := entity.VariantKey("NWL23.classic.blitz")
	r := func(x float64) *entity.SingleRating {
		return &entity.SingleRating{Rating: x, RatingDeviation: 80, Volatility: 0.06}
	}
	ended := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	record := &entity.RatingRecord{GameUUID: "g1", SystemVersion: 2, Lexicon: "NWL23",
		Variant: "classic", TimeControl: "blitz", EndedAt: ended}
	rate := func(rg entity.RatedGame, err error) func(_, _ *entity.SingleRating) (entity.RatedGame, error) {
		return func(_, _ *entity.SingleRating) (entity.RatedGame, error) { return rg, err }
	}
	type row struct {
		Game          string
		User          int32
		System        int16
		Key           string
		Before, After float64
		RD            float64
		Ended         time.Time
	}
	outbox := func() []row {
		rows, err := pool.Query(ctx, `SELECT game_uuid, user_id, system_version, rating_key,
			rating_before, rating_after, rd_after, ended_at FROM rating_outbox ORDER BY id`)
		is.NoErr(err)
		var out []row
		for rows.Next() {
			var x row
			is.NoErr(rows.Scan(&x.Game, &x.User, &x.System, &x.Key, &x.Before, &x.After, &x.RD, &x.Ended))
			out = append(out, x)
		}
		return out
	}

	// Both players' ratings changed.
	is.NoErr(ustore.UpdateRatings(ctx, cesar.UUID, mina.UUID, variant, record,
		rate(entity.RatedGame{Before: [2]*entity.SingleRating{r(1500), r(1600)},
			After: [2]*entity.SingleRating{r(1510), r(1590)}}, nil)))
	got := outbox()
	is.Equal(len(got), 2)
	is.Equal(got[0].Game, "g1")
	is.Equal(got[0].System, int16(2))
	is.Equal(got[0].Key, string(variant))
	is.Equal([2]float64{got[0].Before, got[0].After}, [2]float64{1500, 1510})
	is.Equal([2]float64{got[1].Before, got[1].After}, [2]float64{1600, 1590})
	is.Equal(got[0].RD, 80.0)
	is.True(got[0].Ended.Equal(ended))
	cesarID, err := common.GetUserDBIDByUUID(ctx, pool, cesar.UUID)
	is.NoErr(err)
	is.Equal(int64(got[0].User), int64(cesarID))

	// A player whose rating doesn't change (a fixed-rating bot) gets no row.
	record.GameUUID = "g2"
	is.NoErr(ustore.UpdateRatings(ctx, cesar.UUID, mina.UUID, variant, record,
		rate(entity.RatedGame{Before: [2]*entity.SingleRating{r(1510), r(2050)},
			After: [2]*entity.SingleRating{r(1500), nil}}, nil)))
	is.Equal(len(outbox()), 3)

	// Rating that fails writes nothing; nor does an update without a record.
	record.GameUUID = "g3"
	is.True(ustore.UpdateRatings(ctx, cesar.UUID, mina.UUID, variant, record,
		rate(entity.RatedGame{}, errors.New("no"))) != nil)
	is.NoErr(ustore.UpdateRatings(ctx, cesar.UUID, mina.UUID, variant, nil,
		rate(entity.RatedGame{Before: [2]*entity.SingleRating{r(1500), r(1590)},
			After: [2]*entity.SingleRating{r(1490), r(1600)}}, nil)))
	is.Equal(len(outbox()), 3)
}
