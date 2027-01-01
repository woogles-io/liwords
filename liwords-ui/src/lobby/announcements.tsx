import React, { useCallback, useEffect, useState } from "react";
import { Button, Card, Tabs, Tooltip } from "antd";
import ReactMarkdown from "react-markdown";
import { Link } from "react-router";
import {
  BookOutlined,
  EnvironmentOutlined,
  DesktopOutlined,
  TeamOutlined,
  TrophyOutlined,
  PlayCircleOutlined,
} from "@ant-design/icons";
import { Announcement } from "../gen/api/proto/config_service/config_service_pb";
import { useClient } from "../utils/hooks/connect";
import { ConfigService } from "../gen/api/proto/config_service/config_service_pb";
import { TournamentService } from "../gen/api/proto/tournament_service/tournament_service_pb";
import type { TournamentMetadata } from "../gen/api/proto/tournament_service/tournament_service_pb";
import { LeagueService } from "../gen/api/proto/league_service/league_service_pb";
import type { League, Season } from "../gen/api/proto/ipc/league_pb";
import { useQuery } from "@connectrpc/connect-query";
import { lexiconsOf } from "../broadcasts/feeds";
import { getAllBroadcasts } from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import type { Broadcast } from "../gen/api/proto/broadcast_service/broadcast_service_pb";
import { MatchLexiconDisplay } from "../shared/lexicon_display";
import "./upcoming_tournaments.scss";

export type Announcements = {
  announcements: Array<Announcement>;
};

const formatRelativeTime = (date: Date): string => {
  const now = new Date();
  const diffMs = date.getTime() - now.getTime();
  const diffSecs = Math.floor(diffMs / 1000);
  const diffMins = Math.floor(diffSecs / 60);
  const diffHours = Math.floor(diffMins / 60);
  const diffDays = Math.floor(diffHours / 24);

  if (diffMs < 0) {
    const absSecs = Math.abs(diffSecs);
    const absMins = Math.abs(diffMins);
    const absHours = Math.abs(diffHours);
    const absDays = Math.abs(diffDays);

    if (absSecs < 60) return "just now";
    if (absMins < 60) return `${absMins} min ago`;
    if (absHours < 24) return `${absHours} hour${absHours > 1 ? "s" : ""} ago`;
    return `${absDays} day${absDays > 1 ? "s" : ""} ago`;
  }

  if (diffSecs < 60) return "starting soon";
  if (diffMins < 60) return `in ${diffMins} min`;
  if (diffHours < 24) return `in ${diffHours} hour${diffHours > 1 ? "s" : ""}`;
  return `in ${diffDays} day${diffDays > 1 ? "s" : ""}`;
};

const formatLocalDate = (date: Date): string => {
  return new Intl.DateTimeFormat(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
    hour: "numeric",
    minute: "2-digit",
    timeZoneName: "short",
  }).format(date);
};

const formatLocalTime = (date: Date): string => {
  return new Intl.DateTimeFormat(undefined, {
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
    timeZoneName: "short",
  }).format(date);
};

const BroadcastCard = ({ broadcast }: { broadcast: Broadcast }) => {
  const now = new Date();
  const startDate =
    broadcast.pollStartTime?.seconds != null
      ? new Date(Number(broadcast.pollStartTime.seconds) * 1000)
      : null;
  const isUpcoming = startDate != null && startDate > now;

  return (
    <div className="tournament-card">
      <div className="tournament-header">
        <Link to={`/broadcasts/${broadcast.slug}`} className="tournament-name">
          <PlayCircleOutlined className="tournament-icon" />
          {broadcast.name}
        </Link>
      </div>
      <div className="tournament-details">
        <div className="tournament-meta">
          {broadcast.active ? (
            isUpcoming ? (
              <span className="registration-badge open">Upcoming</span>
            ) : (
              <span className="registration-badge live">Live</span>
            )
          ) : (
            <span className="registration-badge closed">Ended</span>
          )}
          {lexiconsOf(broadcast).map((lexicon, i) => (
            <span className="tournament-lexicon" key={lexicon}>
              {i === 0 && <BookOutlined className="lexicon-icon" />}
              <MatchLexiconDisplay lexiconCode={lexicon} />
            </span>
          ))}
        </div>
        {isUpcoming && startDate && (
          <div className="tournament-time">
            <strong>Starts:</strong> {formatRelativeTime(startDate)} •{" "}
            {formatLocalTime(startDate)}
          </div>
        )}
      </div>
    </div>
  );
};

export const TournamentCard = ({
  tournament,
}: {
  tournament: TournamentMetadata;
}) => {
  const startDate = tournament.scheduledStartTime
    ? new Date(Number(tournament.scheduledStartTime.seconds) * 1000)
    : null;
  const endDate = tournament.scheduledEndTime
    ? new Date(Number(tournament.scheduledEndTime.seconds) * 1000)
    : null;

  const now = new Date();
  const isOngoing = startDate && endDate && now >= startDate && now <= endDate;
  const isUpcoming = startDate && now < startDate;

  // Distinct lexica configured across the tournament's divisions. Empty for
  // IRL-mode or not-yet-configured tournaments, in which case we show nothing.
  const lexica = Array.from(
    new Set(
      (tournament.divisions ?? [])
        .map((d) => d.gameRequest?.lexicon)
        .filter((l): l is string => !!l),
    ),
  );

  return (
    <div className="tournament-card">
      <div className="tournament-header">
        <Link to={tournament.slug} className="tournament-name">
          {tournament.name}
          {tournament.irlMode && (
            <Tooltip title="In Real Life Tournament">
              <EnvironmentOutlined className="tournament-icon" />
            </Tooltip>
          )}
          {tournament.monitored && (
            <Tooltip title="Monitored Tournament">
              <DesktopOutlined className="tournament-icon" />
            </Tooltip>
          )}
        </Link>
        {tournament.firstDirector && (
          <span className="tournament-director">
            {tournament.firstDirector}
          </span>
        )}
      </div>

      <div className="tournament-details">
        <div className="tournament-meta">
          <span className="tournament-registrants">
            <TeamOutlined className="registrants-icon" />
            {tournament.registrantCount}
          </span>
          {lexica.length > 0 && (
            <span className="tournament-lexicon">
              <BookOutlined className="lexicon-icon" />
              {lexica.map((lex, i) => (
                <span key={lex}>
                  {i > 0 ? ", " : ""}
                  <MatchLexiconDisplay lexiconCode={lex} />
                </span>
              ))}
            </span>
          )}
          {isUpcoming && (
            <Tooltip
              title={`Registrations are ${tournament.registrationOpen ? "open" : "closed"}`}
            >
              <span
                className={`registration-badge ${tournament.registrationOpen ? "open" : "closed"}`}
              >
                {tournament.registrationOpen ? "Open" : "Closed"}
              </span>
            </Tooltip>
          )}
          {isOngoing && <span className="registration-badge live">Live</span>}
        </div>

        <div className="tournament-time">
          {isOngoing && startDate && (
            <>
              <strong>Started:</strong> {formatRelativeTime(startDate)} •{" "}
              {formatLocalTime(startDate)}
            </>
          )}
          {isUpcoming && startDate && (
            <>
              <strong>Starts:</strong> {formatRelativeTime(startDate)} •{" "}
              {formatLocalTime(startDate)}
            </>
          )}
          {!isOngoing && !isUpcoming && endDate && (
            <>
              <strong>Ended:</strong> {formatRelativeTime(endDate)} •{" "}
              {formatLocalTime(endDate)}
            </>
          )}
        </div>
      </div>
    </div>
  );
};

interface LeagueWithSeason {
  league: League;
  currentSeason?: Season;
  champion?: string;
  previousSeasonChampion?: {
    seasonNumber: number;
    username: string;
  };
  recentlyCompletedSeason?: {
    seasonNumber: number;
    champion: string;
  };
}

const LeagueStatusCard = ({ leagueData }: { leagueData: LeagueWithSeason }) => {
  const {
    league,
    currentSeason,
    champion,
    previousSeasonChampion,
    recentlyCompletedSeason,
  } = leagueData;

  const getStatusMessage = () => {
    if (!currentSeason) return null;

    // Check for registration open
    if (currentSeason.status === 4) {
      // SEASON_REGISTRATION_OPEN
      const startDate = currentSeason.startDate
        ? new Date(Number(currentSeason.startDate.seconds) * 1000)
        : null;
      return {
        type: "registration" as const,
        message: `Season ${currentSeason.seasonNumber} registration is open`,
        date: startDate,
        dateLabel: "Starts",
      };
    }

    // Check for active season
    if (currentSeason.status === 1) {
      // SEASON_ACTIVE
      const endDate = currentSeason.endDate
        ? new Date(Number(currentSeason.endDate.seconds) * 1000)
        : null;
      return {
        type: "live" as const,
        message: `Season ${currentSeason.seasonNumber} is live!`,
        date: endDate,
        dateLabel: "Ends",
      };
    }

    // Check for completed season with champion
    if (currentSeason.status === 2 && champion) {
      // SEASON_COMPLETED
      return {
        type: "completed" as const,
        message: `Season ${currentSeason.seasonNumber} has ended!`,
        champion,
      };
    }

    // Check for scheduled season with recently completed previous season
    if (currentSeason.status === 0 && recentlyCompletedSeason) {
      // SEASON_SCHEDULED - show previous season's champion
      const startDate = currentSeason.startDate
        ? new Date(Number(currentSeason.startDate.seconds) * 1000)
        : null;
      return {
        type: "completed" as const,
        message: `Season ${recentlyCompletedSeason.seasonNumber} has ended!`,
        champion: recentlyCompletedSeason.champion,
        nextSeasonDate: startDate,
      };
    }

    return null;
  };

  const status = getStatusMessage();
  if (!status) return null;

  return (
    <div className="league-status-card">
      <Link to={`/leagues/${league.slug}`} className="league-name">
        <TrophyOutlined className="league-icon" />
        {league.name}
      </Link>
      <div className="league-status-details">
        <span className={`status-badge ${status.type}`}>
          {status.type === "live" && "Live"}
          {status.type === "registration" && "Registration Open"}
          {status.type === "completed" && "Completed"}
        </span>
        <span className="status-message">{status.message}</span>
        {status.type !== "completed" && status.date && (
          <span className="status-date">
            <strong>{status.dateLabel}:</strong> {formatLocalDate(status.date)}
          </span>
        )}
        {status.type === "completed" && status.champion && (
          <span className="status-champion">
            Champion: <strong>{status.champion}</strong>
          </span>
        )}
        {status.type === "completed" &&
          "nextSeasonDate" in status &&
          status.nextSeasonDate && (
            <span className="status-date">
              <strong>Next season:</strong>{" "}
              {formatLocalDate(status.nextSeasonDate)}
            </span>
          )}
        {previousSeasonChampion && status.type === "live" && (
          <span className="status-previous-champion">
            Season {previousSeasonChampion.seasonNumber} champion:{" "}
            <strong>{previousSeasonChampion.username}</strong>
          </span>
        )}
      </div>
    </div>
  );
};

// Live tournaments can pile up (some misconfigured to run for months, which
// domino edits by hand), so cap the Live Tournaments list and offer a "show
// all" toggle instead of letting it push everything else down.
const LIVE_TOURNAMENTS_CAP = 5;

// A section's tournaments, the online ones under "Online" above the in-person
// ones under "In person": only the online ones can be joined from here. A kind
// keeps its header even when the list has no other kind. cap caps each kind on
// its own, so many online ones cannot push the few in-person ones out of view.
const TournamentList = (props: {
  tournaments: Array<TournamentMetadata>;
  cap?: number;
}) => {
  const capped = (ts: Array<TournamentMetadata>) =>
    props.cap === undefined ? ts : ts.slice(0, props.cap);
  const online = capped(props.tournaments.filter((t) => !t.irlMode));
  const inPerson = capped(props.tournaments.filter((t) => t.irlMode));
  const cards = (ts: Array<TournamentMetadata>) => (
    <div className="tournaments-list">
      {ts.map((t) => (
        <TournamentCard key={t.id} tournament={t} />
      ))}
    </div>
  );
  return (
    <>
      {online.length > 0 && (
        <>
          <div className="tournaments-sublabel">Online</div>
          {cards(online)}
        </>
      )}
      {inPerson.length > 0 && (
        <>
          <div className="tournaments-sublabel">In person</div>
          {cards(inPerson)}
        </>
      )}
    </>
  );
};

// Whether a capped list hides any of its tournaments.
const overCap = (tournaments: Array<TournamentMetadata>, cap: number) =>
  tournaments.filter((t) => !t.irlMode).length > cap ||
  tournaments.filter((t) => t.irlMode).length > cap;

export const TournamentsAndLeaguesContent = ({
  showBroadcasts = true,
}: {
  showBroadcasts?: boolean;
} = {}) => {
  const [upcomingTournaments, setUpcomingTournaments] = useState<
    Array<TournamentMetadata>
  >([]);
  const [pastTournaments, setPastTournaments] = useState<
    Array<TournamentMetadata>
  >([]);
  const [showAllLive, setShowAllLive] = useState(false);
  const tournamentClient = useClient(TournamentService);
  const { data: broadcastsData } = useQuery(getAllBroadcasts, {});

  useEffect(() => {
    (async () => {
      try {
        const resp = await tournamentClient.getRecentAndUpcomingTournaments({});
        const now = new Date();
        const filtered = resp.tournaments.filter((t: TournamentMetadata) => {
          if (!t.scheduledEndTime) return true;
          const endDate = new Date(Number(t.scheduledEndTime.seconds) * 1000);
          return endDate > now;
        });
        setUpcomingTournaments(filtered);
      } catch (error) {
        console.error("Error fetching upcoming tournaments:", error);
      }
    })();
  }, [tournamentClient]);

  useEffect(() => {
    (async () => {
      try {
        const resp = await tournamentClient.getPastTournaments({ limit: 50 });
        setPastTournaments(resp.tournaments);
      } catch (error) {
        console.error("Error fetching past tournaments:", error);
      }
    })();
  }, [tournamentClient]);

  const now = new Date();
  const in14Days = new Date(now.getTime() + 14 * 24 * 60 * 60 * 1000);
  const allBroadcasts = (broadcastsData?.broadcasts ?? []).filter(
    (b) => b.announced,
  );
  const activeBroadcasts = allBroadcasts.filter((b) => b.active);
  const pastBroadcasts = allBroadcasts.filter((b) => !b.active).slice(0, 3);
  const liveBroadcasts = activeBroadcasts.filter((b) => {
    const s = b.pollStartTime?.seconds;
    return s == null || new Date(Number(s) * 1000) <= now;
  });
  // Only show upcoming broadcasts starting within the next 14 days.
  const upcomingBroadcasts = activeBroadcasts.filter((b) => {
    const s = b.pollStartTime?.seconds;
    if (s == null) return false;
    const start = new Date(Number(s) * 1000);
    return start > now && start <= in14Days;
  });

  // upcomingTournaments holds tournaments that have not yet ended (or have no
  // end time). Split them: not-yet-started ones stay "Upcoming", while
  // already-started ones become "Live". Tournaments with a start time in the
  // past but no end time are treated as live (ongoing indefinitely), and any
  // not-ended tournament without a start time is also shown as live so it is
  // not silently dropped.
  const notStartedTournaments = upcomingTournaments.filter((t) => {
    if (!t.scheduledStartTime) return false;
    const start = new Date(Number(t.scheduledStartTime.seconds) * 1000);
    return now < start;
  });
  // Source list is ordered by start time ascending; reversing yields
  // descending (latest start first) for the live section.
  const liveTournaments = upcomingTournaments
    .filter((t) => {
      if (!t.scheduledStartTime) return true;
      const start = new Date(Number(t.scheduledStartTime.seconds) * 1000);
      return now >= start;
    })
    .slice()
    .reverse();

  const isEmpty =
    (!showBroadcasts ||
      (activeBroadcasts.length === 0 && pastBroadcasts.length === 0)) &&
    upcomingTournaments.length === 0 &&
    pastTournaments.length === 0;

  return (
    <div className="tournaments-leagues-content">
      {showBroadcasts && liveBroadcasts.length > 0 && (
        <>
          <h4>Live Broadcasts</h4>
          <div className="tournaments-list">
            {liveBroadcasts.map((b) => (
              <BroadcastCard key={b.uuid} broadcast={b} />
            ))}
          </div>
        </>
      )}

      {liveTournaments.length > 0 && (
        <>
          <h4>Live Tournaments</h4>
          <TournamentList
            tournaments={liveTournaments}
            cap={showAllLive ? undefined : LIVE_TOURNAMENTS_CAP}
          />
          {!showAllLive && overCap(liveTournaments, LIVE_TOURNAMENTS_CAP) && (
            <Button
              type="link"
              className="show-more-live"
              onClick={() => setShowAllLive(true)}
            >
              Show all {liveTournaments.length} live tournaments
            </Button>
          )}
        </>
      )}

      {showBroadcasts && upcomingBroadcasts.length > 0 && (
        <>
          <h4>Upcoming Broadcasts</h4>
          <div className="tournaments-list">
            {upcomingBroadcasts.map((b) => (
              <BroadcastCard key={b.uuid} broadcast={b} />
            ))}
          </div>
        </>
      )}

      {notStartedTournaments.length > 0 && (
        <>
          <h4>Upcoming Tournaments</h4>
          <TournamentList tournaments={notStartedTournaments} />
        </>
      )}

      {isEmpty && <div className="empty-state">No tournaments</div>}

      {pastTournaments.length > 0 && (
        <>
          <h4>Past Tournaments</h4>
          <TournamentList tournaments={pastTournaments} />
        </>
      )}

      {showBroadcasts && pastBroadcasts.length > 0 && (
        <>
          <h4>Past Broadcasts</h4>
          <div className="tournaments-list">
            {pastBroadcasts.map((b) => (
              <BroadcastCard key={b.uuid} broadcast={b} />
            ))}
          </div>
        </>
      )}
    </div>
  );
};

const AnnouncementsContent = () => {
  const [announcements, setAnnouncements] = useState<Array<Announcement>>([]);
  const configClient = useClient(ConfigService);

  useEffect(() => {
    (async () => {
      const resp = await configClient.getAnnouncements({});
      setAnnouncements(resp.announcements);
    })();
  }, [configClient]);

  const renderAnnouncements = announcements.map((a, idx) => (
    <a href={a.link} target="_blank" rel="noopener noreferrer" key={idx}>
      <li>
        <h4>
          {a.pinned && (
            <span role="img" aria-label="Pinned" title="Pinned">
              📌{" "}
            </span>
          )}
          {a.title}
        </h4>
        <div>
          <ReactMarkdown
            components={{
              img: ({ src }) => <img src={src} style={{ maxWidth: 300 }} />,
            }}
          >
            {a.body}
          </ReactMarkdown>
        </div>
      </li>
    </a>
  ));

  return <ul className="announcements-list">{renderAnnouncements}</ul>;
};

export const LeaguesContent = () => {
  const [leagueStatuses, setLeagueStatuses] = useState<LeagueWithSeason[]>([]);
  const leagueClient = useClient(LeagueService);

  useEffect(() => {
    (async () => {
      try {
        const leaguesResp = await leagueClient.getAllLeagues({
          activeOnly: true,
        });
        const statuses: LeagueWithSeason[] = [];

        for (const league of leaguesResp.leagues) {
          try {
            // Get 2 most recent seasons - includes champion info from server
            const recentSeasonsResp = await leagueClient.getRecentSeasons({
              leagueId: league.slug,
              limit: 2,
            });
            const recentSeasons = recentSeasonsResp.seasons;
            if (recentSeasons.length === 0) continue;

            // Most recent season is first (ordered by season_number DESC)
            const currentSeason = recentSeasons[0];

            // Helper to extract champion from a season's divisions
            const getChampionFromSeason = (
              season: (typeof recentSeasons)[0],
            ): string | undefined => {
              const div1 = season.divisions.find((d) => d.divisionNumber === 1);
              if (div1 && div1.standings.length > 0) {
                const championStanding = div1.standings.find(
                  (s) => s.result === 4,
                );
                if (championStanding) {
                  return championStanding.username;
                }
              }
              return undefined;
            };

            // Get champion if current season is completed
            let champion: string | undefined;
            if (currentSeason && currentSeason.status === 2) {
              // SEASON_COMPLETED
              champion = getChampionFromSeason(currentSeason);
            }

            // If current season is SCHEDULED (not started yet), check previous season
            // This handles the case where Season N+1 is scheduled but Season N just completed
            let recentlyCompletedSeason:
              | { seasonNumber: number; champion: string }
              | undefined;
            if (
              currentSeason &&
              currentSeason.status === 0 &&
              recentSeasons.length > 1
            ) {
              // SEASON_SCHEDULED
              const prevSeason = recentSeasons[1];
              if (prevSeason && prevSeason.status === 2) {
                // Previous season is COMPLETED
                const prevChampion = getChampionFromSeason(prevSeason);
                if (prevChampion) {
                  recentlyCompletedSeason = {
                    seasonNumber: prevSeason.seasonNumber,
                    champion: prevChampion,
                  };
                }
              }
            }

            // Get previous season champion if current season is active and within 7 days of start
            let previousSeasonChampion:
              | { seasonNumber: number; username: string }
              | undefined;
            if (
              currentSeason &&
              currentSeason.status === 1 &&
              recentSeasons.length > 1
            ) {
              // SEASON_ACTIVE
              const startDate = currentSeason.startDate
                ? new Date(Number(currentSeason.startDate.seconds) * 1000)
                : null;
              const now = new Date();
              const sevenDaysMs = 7 * 24 * 60 * 60 * 1000;

              if (
                startDate &&
                now.getTime() - startDate.getTime() < sevenDaysMs
              ) {
                // Get the previous season (second in list)
                const prevSeason = recentSeasons[1];
                if (
                  prevSeason &&
                  prevSeason.seasonNumber === currentSeason.seasonNumber - 1
                ) {
                  const prevChampion = getChampionFromSeason(prevSeason);
                  if (prevChampion) {
                    previousSeasonChampion = {
                      seasonNumber: prevSeason.seasonNumber,
                      username: prevChampion,
                    };
                  }
                }
              }
            }

            statuses.push({
              league,
              currentSeason,
              champion,
              previousSeasonChampion,
              recentlyCompletedSeason,
            });
          } catch (error) {
            console.error(
              `Error fetching season for league ${league.name}:`,
              error,
            );
          }
        }

        setLeagueStatuses(statuses);
      } catch (error) {
        console.error("Error fetching leagues:", error);
      }
    })();
  }, [leagueClient]);

  // GetAllLeagues already returns leagues ORDER BY name and filter() preserves
  // that order, so Collins (CSW) stays first with no extra sort.
  const activeLeagues = leagueStatuses.filter((ls) => {
    if (!ls.currentSeason) return false;
    // Show if active, registration open, or recently completed with champion
    if (ls.currentSeason.status === 4) return true; // Registration open
    if (ls.currentSeason.status === 1) return true; // Active
    if (ls.currentSeason.status === 2 && ls.champion) return true; // Completed with champion
    if (ls.currentSeason.status === 0 && ls.recentlyCompletedSeason)
      return true; // Scheduled with recently completed prev season
    return false;
  });

  return (
    <div className="tournaments-leagues-content">
      {activeLeagues.length > 0 ? (
        <>
          <h4>Leagues</h4>
          <div className="leagues-list">
            {activeLeagues.map((ls) => (
              <LeagueStatusCard key={ls.league.uuid} leagueData={ls} />
            ))}
          </div>
        </>
      ) : (
        <div className="empty-state">No leagues</div>
      )}
    </div>
  );
};

const WIDGET_TAB_STORAGE_KEY = "lastAnnouncementsWidgetTab";
const DEFAULT_WIDGET_TAB = "tournaments-leagues";

export const AnnouncementsWidget = () => {
  const items = [
    {
      key: "tournaments-leagues",
      label: "Events",
      children: <TournamentsAndLeaguesContent />,
    },
    {
      key: "leagues",
      label: "Leagues",
      children: <LeaguesContent />,
    },
    {
      key: "announcements",
      label: "Announcements",
      children: <AnnouncementsContent />,
    },
  ];

  // Open on the tab last picked in this browser, if it still exists.
  const [activeTab, setActiveTab] = useState(() => {
    const saved = localStorage.getItem(WIDGET_TAB_STORAGE_KEY);
    return items.find((item) => item.key === saved)?.key ?? DEFAULT_WIDGET_TAB;
  });
  const onTabChange = useCallback((tab: string) => {
    setActiveTab(tab);
    localStorage.setItem(WIDGET_TAB_STORAGE_KEY, tab);
  }, []);

  return (
    <Card className="announcements-card">
      <Tabs
        activeKey={activeTab}
        onChange={onTabChange}
        items={items}
        centered
      />
    </Card>
  );
};
