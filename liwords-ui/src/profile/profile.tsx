import React, {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import { Card, Carousel, message } from "antd";
import { TopBar } from "../navigation/topbar";
import { PettableAvatar, PlayerAvatar } from "../shared/player_avatar";
import { UsernameWithContext } from "../shared/usernameWithContext";
import { moderateUser } from "../mod/moderate";
import { DisplayFlag } from "../shared/display_flag";
import { useLoginStateStoreContext } from "../store/store";
import "./profile.scss";
import "./stats/stats.scss";
import { BioCard } from "./bio";
import moment from "moment";
import { GameCard } from "./gameCard";
import { GamesHistoryCard } from "./games_history";
import {
  GameEndReason,
  GameInfoResponse,
} from "../gen/api/proto/ipc/omgwords_pb";
import { flashError, useClient } from "../utils/hooks/connect";
import { ProfileService } from "../gen/api/proto/user_service/user_service_pb";
import { GameMetadataService } from "../gen/api/proto/game_service/game_service_pb";
import { AnnotatedGamesResponse_AnnotatedGame } from "../gen/api/proto/omgwords_service/omgwords_pb";
import { GameEventService } from "../gen/api/proto/omgwords_service/omgwords_pb";
import { AnnotatedGamesHistoryCard } from "./annotated_games_history";
import { UserCollectionsCard } from "./user_collections";
import variables from "../base.module.scss";
import { useQuery } from "@connectrpc/connect-query";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { BADGE_DESCRIPTIONS } from "../gen/badges";
import { getGamesAnalysisStatus } from "../gen/api/proto/analysis_service/analysis_service-AnalysisService_connectquery";
import { Badge } from "./badge";
import { DisplayUserOrganizations } from "./organizations";
import { useBriefProfile } from "../utils/brief_profiles";
import { Window } from "../gen/api/proto/stats_service/stats_service_pb";
import { AggregateStatsCard } from "./stats/aggregate_stats";
import { GameRatings } from "./stats/game_ratings";
import { HeadToHeadCard } from "./stats/head_to_head";
import { PoolName } from "./stats/pool_name";
import { type ProfileRatings, usePlayerSummary } from "./stats/queries";
const { screenSizeTablet } = variables;

export const PlayerProfile = React.memo(() => {
  const gamesPageSize = 24;
  const annotatedPageSize = 20;
  const { loginState } = useLoginStateStoreContext();
  const { username } = useParams();
  const navigate = useNavigate();
  const viewer = loginState.loggedIn ? loginState.username : undefined;
  if (viewer && !username) {
    navigate(`/profile/${viewer}`, { replace: true });
  }
  const location = useLocation();
  // Show username's profile
  const [ratings, setRatings] = useState<ProfileRatings | null>(null);
  const [statsWindow, setStatsWindow] = useState(Window.LAST_100);
  const summary = usePlayerSummary(username, statsWindow);
  const [userID, setUserID] = useState("");
  // The URL's spelling of the name may differ in case from the account's
  // ("hastybot" for HastyBot); show the account's.
  const briefProfile = useBriefProfile(userID);
  const shownUsername = briefProfile?.username || username;
  const [userFetched, setUserFetched] = useState(false);
  const [fullName, setFullName] = useState("");
  // const [avatarUrl, setAvatarUrl] = useState('');
  const [avatarsEditable, setAvatarsEditable] = useState(false);
  const [bio, setBio] = useState("");
  const [showGameTable, setShowGameTable] = useState(false);
  const [countryCode, setCountryCode] = useState("");
  const [bioLoaded, setBioLoaded] = useState(false);
  const [badges, setBadges] = useState<string[]>([]);
  const [recentGames, setRecentGames] = useState<{
    numGames: number;
    offset: number;
    array: Array<GameInfoResponse>;
  }>({ numGames: gamesPageSize, offset: 0, array: [] });
  // The newest games, for the "Recent games" cards, whatever page the game
  // history table is on.
  const [latestGames, setLatestGames] = useState<{
    username: string;
    array: Array<GameInfoResponse>;
  } | null>(null);
  const [recentAnnotatedGames, setRecentAnnotatedGames] = useState<
    Array<AnnotatedGamesResponse_AnnotatedGame>
  >([]);
  const [hasMoreAnnotatedGames, setHasMoreAnnotatedGames] = useState(true);
  const [recentGamesOffset, setRecentGamesOffset] = useState(0);
  const [recentAnnotatedGamesOffset, setRecentAnnotatedGamesOffset] =
    useState(0);
  const [missingBirthdate, setMissingBirthdate] = useState(true); // always true except for self
  const profileClient = useClient(ProfileService);
  const gameMetadataClient = useClient(GameMetadataService);
  const gameEventClient = useClient(GameEventService);

  const checkWide = useMemo(
    () => window.matchMedia(`(min-width: ${screenSizeTablet}px)`),
    [],
  );
  const [isWide, setIsWide] = useState(checkWide.matches);
  useEffect(() => {
    const handler = (evt: MediaQueryListEvent) => {
      setIsWide(evt.matches);
    };
    checkWide.addEventListener("change", handler);
    return () => {
      checkWide.removeEventListener("change", handler);
    };
  }, [checkWide]);
  const eltsPerRow = isWide ? 4 : 2;

  useEffect(() => {
    if (!username) {
      return;
    }

    const getProfile = async () => {
      try {
        const resp = await profileClient.getProfile({ username });
        setUserFetched(true);
        setMissingBirthdate(!resp.birthDate);
        setRatings(JSON.parse(resp.ratingsJson).Data);
        setUserID(resp.userId);
        setCountryCode(resp.countryCode);
        setFullName(resp.fullName);
        // setAvatarUrl(resp.avatarUrl);
        setAvatarsEditable(resp.avatarsEditable);
        setBio(resp.about);
        setBioLoaded(true);
        setBadges(resp.badgeCodes);
      } catch (e) {
        setUserFetched(true);
        flashError(e);
      }
    };

    getProfile();
  }, [username, location.pathname, profileClient]);

  const [queriedRecentGamesOffset, setQueriedRecentGamesOffset] =
    useState(recentGamesOffset);
  const reentrancyCheck = useRef<Record<string, never>>(undefined);

  useEffect(() => {
    if (!username) {
      return;
    }
    const hiddenObject = {}; // allocate a new thing every time
    reentrancyCheck.current = hiddenObject;
    (async () => {
      try {
        let queriedOffset = queriedRecentGamesOffset;
        const resp = await gameMetadataClient.getRecentGames({
          username,
          numGames: gamesPageSize,
          offset: queriedOffset,
        });

        // XXX: connect should support AbortController, but I'm not sure
        // what to do here.
        // Outdated axios does not support fetch()-compatible AbortController.
        if (reentrancyCheck.current !== hiddenObject) return;
        // If the array is empty and it is not the first page,
        // use binary search to find the last page with content.
        if (!resp.gameInfo.length && queriedOffset > 0) {
          // The maximum valid page number is before the empty page retrieved.
          const maxGuess = Math.max(
            Math.floor(queriedOffset / gamesPageSize - 1),
            0,
          );
          let guessBit = 1;
          while (guessBit < maxGuess) guessBit *= 2;
          let guess = 0;
          for (; guessBit >= 1; guessBit /= 2) {
            const newGuess = guess + guessBit;
            if (newGuess <= maxGuess) {
              const resp2 = await gameMetadataClient.getRecentGames({
                username,
                numGames: gamesPageSize,
                offset: newGuess * gamesPageSize,
              });

              if (reentrancyCheck.current !== hiddenObject) return;
              if (resp2.gameInfo.length) {
                // This is within range.
                guess = newGuess;
              }
            }
          }
          queriedOffset = guess * gamesPageSize;
        }
        if (queriedRecentGamesOffset !== queriedOffset) {
          // This will re-fetch that last page.
          setRecentGamesOffset(queriedOffset);
          setQueriedRecentGamesOffset(queriedOffset);
        } else {
          setRecentGames({
            numGames: gamesPageSize,
            offset: queriedOffset,
            array: resp.gameInfo,
          });
          if (queriedOffset === 0) {
            setLatestGames({ username, array: resp.gameInfo });
          }
        }
      } catch (e) {
        flashError(e);
      }
    })();
  }, [username, queriedRecentGamesOffset, gameMetadataClient]);

  // The history table opened on a later page: fetch the newest games for the
  // cards on their own.
  const haveLatestGames = latestGames?.username === username;
  useEffect(() => {
    if (!username || haveLatestGames || queriedRecentGamesOffset === 0) {
      return;
    }
    let current = true;
    (async () => {
      try {
        const resp = await gameMetadataClient.getRecentGames({
          username,
          numGames: gamesPageSize,
          offset: 0,
        });
        if (current) setLatestGames({ username, array: resp.gameInfo });
      } catch (e) {
        flashError(e);
      }
    })();
    return () => {
      current = false;
    };
  }, [username, haveLatestGames, queriedRecentGamesOffset, gameMetadataClient]);

  useEffect(() => {
    // offset and numGames are int32 in the protobuf.
    const maxPage = Math.floor(((1 << 30) * 2 - 1) / gamesPageSize);
    const adjustedRecentGamesOffset = Math.max(
      Math.min(recentGamesOffset, maxPage * gamesPageSize),
      0,
    );
    if (recentGamesOffset !== adjustedRecentGamesOffset) {
      setRecentGamesOffset(adjustedRecentGamesOffset);
    } else {
      const t = setTimeout(() => {
        setQueriedRecentGamesOffset(recentGamesOffset);
      }, 500);
      return () => {
        clearTimeout(t);
      };
    }
  }, [recentGamesOffset]);

  // A page found by position instead of offset (after a jump to a date, and
  // Prev/Next from there): cheap however far back, but its page number is
  // unknown. Null when the table pages by offset.
  const [keysetPage, setKeysetPage] = useState<Array<GameInfoResponse> | null>(
    null,
  );
  // The keyset page is the oldest: nothing older to go Next to.
  const [keysetAtOldest, setKeysetAtOldest] = useState(false);
  const fetchKeyset = useCallback(
    async (page: {
      beforeGameId?: string;
      before?: bigint;
      afterGameId?: string;
      after?: bigint;
    }): Promise<void> => {
      if (!username) return;
      try {
        const resp = await gameMetadataClient.getRecentGames({
          username,
          numGames: gamesPageSize,
          ...page,
        });
        const firstMs = resp.gameInfo[0]?.lastUpdate
          ? timestampDate(resp.gameInfo[0].lastUpdate).getTime()
          : undefined;
        if (
          page.before &&
          firstMs !== undefined &&
          firstMs > Number(page.before) + 60000
        ) {
          // A server older than position paging ignores the request and
          // returns the newest games; say so rather than show them as the
          // jump. (Prev/Next by position follow only a jump that worked.)
          message.info("Jumping to a date is not available yet.");
          return;
        }
        if (page.afterGameId && resp.gameInfo.length < gamesPageSize) {
          // Fewer than a page of newer games: that is the start of the
          // history, so show the ordinary first page.
          setKeysetPage(null);
          setRecentGamesOffset(0);
          setQueriedRecentGamesOffset(0);
          return;
        }
        if (!resp.gameInfo.length && (page.before || page.beforeGameId)) {
          // Nothing older: show the oldest page instead (a jump to before
          // the first game, or Next from a full page that was the last).
          await fetchOldest();
          return;
        }
        if (!resp.gameInfo.length) {
          // No games at all: stay where the table is.
          return;
        }
        setKeysetAtOldest(!!page.after);
        setKeysetPage(resp.gameInfo);
      } catch (e) {
        flashError(e);
      }
    },
    // fetchOldest is declared below and only calls back into this.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [username, gameMetadataClient],
  );
  // The oldest games, found from the start of time.
  const fetchOldest = useCallback(
    () => fetchKeyset({ after: BigInt(1) }),
    [fetchKeyset],
  );
  const handleJumpToTime = useCallback(
    (ms: number) => fetchKeyset({ before: BigInt(ms) }),
    [fetchKeyset],
  );

  const fetchPrev = useCallback(() => {
    setRecentGamesOffset((r) => Math.max(r - gamesPageSize, 0));
  }, []);
  // Unbounded. It is possible to paginate many empty pages behind what exists by clicking Next many times rapidly.
  const fetchNext = useCallback(() => {
    setRecentGamesOffset((r) => r + gamesPageSize);
  }, []);

  const fetchPrevAnnotatedGames = useCallback(() => {
    setRecentAnnotatedGamesOffset((r) => Math.max(r - annotatedPageSize, 0));
  }, []);
  const fetchNextAnnotatedGames = useCallback(() => {
    setRecentAnnotatedGamesOffset((r) => r + annotatedPageSize);
  }, []);

  const handleChangePageNumber = useCallback(
    (value: number | string | null) => {
      if (
        value != null &&
        String(value) === String(Math.floor(Number(value)))
      ) {
        const valueNum = Math.max(1, Math.floor(Number(value)));
        setKeysetPage(null);
        setRecentGamesOffset((valueNum - 1) * gamesPageSize);
      }
    },
    [],
  );

  useEffect(() => {
    if (!userID) {
      return;
    }
    (async () => {
      try {
        const resp = await gameEventClient.getGamesForEditor({
          userId: userID,
          limit: annotatedPageSize,
          offset: recentAnnotatedGamesOffset,
        });
        setRecentAnnotatedGames(resp.games);
        // If we got fewer games than requested, there are no more
        setHasMoreAnnotatedGames(resp.games.length === annotatedPageSize);
      } catch (e) {
        console.log(e);
      }
    })();
  }, [gameEventClient, userID, recentAnnotatedGamesOffset]);

  const player = {
    fullName: fullName,
    userId: userID, // for name-based avatar initial to work
  };
  const avatarEditable = avatarsEditable && viewer === username;

  const puzzleCards = useMemo(() => {
    const data = [];
    for (const variant in ratings) {
      if (ratings.hasOwnProperty(variant) && variant.includes("puzzle")) {
        data.push({
          variant: variant,
          ratings: ratings[variant],
        });
      }
    }
    if (!ratings) {
      return;
    }
    const ret = data.map((v) => {
      const rating = v.ratings?.r.toFixed(0);
      const lastPlayed =
        v.ratings?.ts &&
        moment(new Date(v.ratings?.ts * 1000)).format("MMM DD, YYYY");
      return (
        <Card
          className="puzzle-stats"
          title={<PoolName pool={v.variant} />}
          key={v.variant}
        >
          {rating && <h3 className="rating">{rating}</h3>}
          {rating && <p className="rating-date">on {lastPlayed}</p>}
        </Card>
      );
    });
    return ret;
  }, [ratings]);

  const latestArray = useMemo(
    () =>
      latestGames && latestGames.username === username ? latestGames.array : [],
    [latestGames, username],
  );
  const recentGameIds = useMemo(
    () => [
      ...new Set(
        [...(recentGames?.array ?? []), ...(keysetPage ?? []), ...latestArray]
          .map((g) => g.gameId)
          .filter(Boolean) as string[],
      ),
    ],
    [recentGames, keysetPage, latestArray],
  );
  const { data: analysisStatusData } = useQuery(
    getGamesAnalysisStatus,
    { gameIds: recentGameIds },
    { enabled: recentGameIds.length > 0 },
  );
  const analyzedGameIds = useMemo(
    () => new Set(analysisStatusData?.analyzedGameIds ?? []),
    [analysisStatusData],
  );

  const gameCards = useMemo(() => {
    const ret = latestArray
      .filter(
        (g) => g.players?.length && g.gameEndReason !== GameEndReason.CANCELLED,
      )
      .map((g) => (
        <GameCard
          game={g}
          key={g.gameId}
          userID={userID}
          hasAnalysis={analyzedGameIds.has(g.gameId ?? "")}
        />
      ));
    return ret;
  }, [latestArray, userID, analyzedGameIds]);

  const emptyCards = (n: number, f: (n: number) => boolean) => {
    const ret = [];
    while (f(n)) {
      ret.push(<div key={`empty-${n}`} />);
      ++n;
    }
    return ret;
  };

  return (
    <>
      <TopBar />
      {userID && (
        <div className="profile">
          <header>
            <div>
              <div className="user-info">
                <PettableAvatar>
                  <PlayerAvatar
                    player={player}
                    editable={avatarEditable}
                    username={username}
                  />
                  <h3>
                    {username ? (
                      <UsernameWithContext
                        omitProfileLink
                        omitSendMessage
                        fullName={fullName}
                        includeFlag
                        username={shownUsername ?? username}
                        userID={userID}
                        showModTools
                        moderate={moderateUser}
                        omitBadges
                      />
                    ) : (
                      <span className="user">
                        <span>{fullName}</span>
                        <DisplayFlag countryCode={countryCode} />
                      </span>
                    )}
                  </h3>
                </PettableAvatar>
              </div>
              {!(missingBirthdate && viewer === username) && (
                <BioCard bio={bio} bioLoaded={bioLoaded} />
              )}
              {badges.map((b) => (
                <div key={b} style={{ marginBottom: 16 }}>
                  <Badge name={b} width={36} />
                  <span style={{ marginLeft: 8 }}>{BADGE_DESCRIPTIONS[b]}</span>
                </div>
              ))}
              {username && (
                <DisplayUserOrganizations
                  username={username}
                  firstOrganizationCode={briefProfile?.titleOrganizationCode}
                />
              )}
              {missingBirthdate && viewer === username && (
                <div className="bio">
                  <Link to={"/settings/personal"}>
                    Let us know your birthdate
                  </Link>{" "}
                  to share your bio and details
                </div>
              )}
            </div>
            <AggregateStatsCard pools={summary.data?.pools} />
          </header>
          {username && (
            <>
              <GameRatings
                key={username}
                username={username}
                pools={summary.data?.pools}
                failed={summary.isError}
                loading={summary.isFetching}
                ratings={ratings}
                statsWindow={statsWindow}
                onWindowChange={setStatsWindow}
                loggedIn={loginState.loggedIn}
                eltsPerRow={eltsPerRow}
              />
              {loginState.loggedIn && (
                <HeadToHeadCard
                  key={`h2h-${username}`}
                  viewer={loginState.username}
                  username={shownUsername ?? username}
                />
              )}
            </>
          )}
          {!!puzzleCards?.length && (
            <>
              <h2>Puzzle Ratings</h2>
              <Carousel
                arrows
                className="puzzle-items"
                slidesToScroll={eltsPerRow}
                slidesToShow={eltsPerRow}
                swipeToSlide
                swipe
                infinite={false}
              >
                {puzzleCards}
                {emptyCards(
                  puzzleCards.length,
                  (n) => n % (n <= eltsPerRow ? eltsPerRow : n) !== 0,
                )}
              </Carousel>
            </>
          )}
          {!!gameCards?.length && (
            <>
              <h2>Recent games</h2>
              <Carousel
                arrows
                className="game-items"
                slidesToScroll={eltsPerRow}
                slidesToShow={eltsPerRow}
                rows={gameCards.length > eltsPerRow ? 2 : 1}
                swipeToSlide
                swipe
                infinite={false}
              >
                {gameCards}
                {emptyCards(
                  gameCards.length,
                  (n) => n % (n <= 2 * eltsPerRow ? eltsPerRow : n) !== 0,
                )}
              </Carousel>
            </>
          )}
          <p
            className="show-games-toggle"
            onClick={() => {
              setShowGameTable((x) => !x);
            }}
          >
            {!showGameTable ? "Show game table" : "Hide game table"}
          </p>
          {username && showGameTable && (
            <GamesHistoryCard
              games={keysetPage ?? recentGames.array}
              username={username}
              userID={userID}
              analyzedGameIds={analyzedGameIds}
              fetchPrev={
                keysetPage
                  ? () => fetchKeyset({ afterGameId: keysetPage[0].gameId })
                  : recentGamesOffset > 0
                    ? fetchPrev
                    : undefined
              }
              fetchNext={
                keysetPage
                  ? keysetPage.length < gamesPageSize || keysetAtOldest
                    ? undefined
                    : () =>
                        fetchKeyset({
                          beforeGameId:
                            keysetPage[keysetPage.length - 1].gameId,
                        })
                  : recentGames.array.length < recentGames.numGames
                    ? undefined
                    : fetchNext
              }
              pageNumberUnknown={!!keysetPage}
              currentOffset={recentGames.offset}
              currentPageSize={recentGames.numGames}
              desiredOffset={recentGamesOffset}
              desiredPageSize={gamesPageSize}
              onChangePageNumber={handleChangePageNumber}
              onJumpToTime={handleJumpToTime}
            />
          )}

          {username && userID && (
            <UserCollectionsCard
              userUuid={userID}
              isOwnProfile={loginState.userID === userID}
            />
          )}

          {username &&
            !(
              recentAnnotatedGamesOffset === 0 && !recentAnnotatedGames?.length
            ) && (
              <AnnotatedGamesHistoryCard
                games={recentAnnotatedGames}
                fetchPrev={
                  recentAnnotatedGamesOffset > 0
                    ? fetchPrevAnnotatedGames
                    : undefined
                }
                fetchNext={
                  hasMoreAnnotatedGames ? fetchNextAnnotatedGames : undefined
                }
                loggedInUserID={loginState.userID}
                showAnnotator={false}
              />
            )}
        </div>
      )}

      {userFetched && !userID && username && (
        <div className="not-found">User not found.</div>
      )}
      {!username && (
        <div className="not-found">Login or register to view your profile.</div>
      )}
    </>
  );
});
