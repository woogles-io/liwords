import React, { useState } from "react";
import ReactMarkdown from "react-markdown";
import {
  Spin,
  Button,
  Grid,
  Tag,
  Table,
  Tabs,
  Typography,
  Space,
  App,
  Select,
  Popconfirm,
  Popover,
} from "antd";

const { useBreakpoint } = Grid;
import type { TableColumnsType } from "antd";
import { LinkOutlined, PlayCircleOutlined } from "@ant-design/icons";
import { useParams, Link, useNavigate } from "react-router";
import {
  useQuery,
  useMutation,
  useTransport,
  callUnaryMethod,
} from "@connectrpc/connect-query";
import {
  getBroadcast,
  getBroadcastGames,
  getBroadcastGameStats,
  getBroadcastAllGames,
  claimGame,
  unclaimGame,
  listSlots,
  assignSlot,
  getSlotCurrentGame,
  getDivisionSettings,
} from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import type {
  BroadcastRoundGame,
  BroadcastSlot,
} from "../gen/api/proto/broadcast_service/broadcast_service_pb";
import { TopBar } from "../navigation/topbar";
import { useLoginStateStoreContext } from "../store/store";
import { hasPermission, Perm } from "../mod/perms";
import { BroadcastDirectorPanel } from "./BroadcastDirectorPanel";
import { BroadcastEvent } from "../events/BroadcastEvent";
import { BroadcastAnnotatorPanel } from "./BroadcastAnnotatorPanel";
import { FeedPicker } from "./FeedPicker";
import { feedLabel, gameSettings } from "./feeds";
import { Code, ConnectError } from "@connectrpc/connect";
import { AlignedScorePair } from "../shared/score_pair";
import { flashError } from "../utils/hooks/connect";
import { useQueryClient } from "@tanstack/react-query";
import { StandingsTab } from "./tabs/StandingsTab";
import { LiveNowTab } from "./tabs/LiveNowTab";
import { RecentlyCompletedTab } from "./tabs/RecentlyCompletedTab";
import { ArchiveTab } from "./tabs/ArchiveTab";
import { HighlightsTab } from "./tabs/HighlightsTab";

const { Title, Text } = Typography;

export const BroadcastRoom: React.FC = () => {
  const { slug } = useParams<{ slug: string }>();
  const navigate = useNavigate();
  const { loginState } = useLoginStateStoreContext();
  const { message, modal } = App.useApp();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const [selectedRound, setSelectedRound] = useState<number>(0);
  const [selectedFeed, setSelectedFeed] = useState(0);
  const [selectedDivision, setSelectedDivision] = useState<string>("");
  const [activeTab, setActiveTab] = useState("pairings");
  const screens = useBreakpoint();

  const {
    data: broadcastData,
    isLoading: broadcastLoading,
    error: broadcastError,
    refetch: refetchBroadcast,
    isFetching: broadcastFetching,
  } = useQuery(
    getBroadcast,
    { slug: slug ?? "", division: selectedDivision, feedId: selectedFeed },
    { enabled: !!slug },
  );
  const feeds = broadcastData?.feeds ?? [];
  const activeFeed = selectedFeed || (feeds[0]?.id ?? 0);
  const pickFeed = (id: number) => {
    setSelectedFeed(id);
    setSelectedDivision("");
    setSelectedRound(0);
  };

  const activeDivision =
    broadcastData?.divisions?.[0] && !selectedDivision
      ? broadcastData.divisions[0]
      : selectedDivision;

  const totalRounds = broadcastData?.totalRounds || 1;
  const rawRound =
    selectedRound || (broadcastData?.broadcast?.currentRound ?? 1);
  const activeRound = Math.min(Math.max(rawRound, 1), totalRounds);

  const { data: gamesData, isLoading: gamesLoading } = useQuery(
    getBroadcastGames,
    {
      slug: slug ?? "",
      round: activeRound,
      division: activeDivision,
      feedId: activeFeed,
    },
    { enabled: !!slug && activeRound > 0, refetchInterval: 30_000 },
  );

  const { data: statsData } = useQuery(
    getBroadcastGameStats,
    { slug: slug ?? "" },
    { enabled: !!slug, refetchInterval: 30_000 },
  );

  const { data: allGamesData } = useQuery(
    getBroadcastAllGames,
    { slug: slug ?? "" },
    { enabled: !!slug && activeTab === "archive", refetchInterval: 30_000 },
  );

  const { data: slotsData } = useQuery(
    listSlots,
    { slug: slug ?? "" },
    { enabled: !!slug, refetchInterval: 10_000 },
  );

  const claimMutation = useMutation(claimGame, {
    onSuccess: (resp) => {
      if (resp.gameId) {
        navigate(`/editor/${resp.gameId}`);
      }
    },
    onError: (e) => message.error(`Could not claim game: ${e.message}`),
  });

  const removeMutation = useMutation(unclaimGame, {
    onSuccess: () =>
      ["GetBroadcastGames", "GetBroadcastGameStats"].forEach((methodName) =>
        queryClient.invalidateQueries({
          queryKey: ["connect-query", { methodName }],
        }),
      ),
    onError: (e) => flashError(e),
  });

  const assignSlotMutation = useMutation(assignSlot, {
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: ["connect-query", { methodName: "ListSlots" }],
      });
    },
    onError: (e) => flashError(e),
  });

  const mayAnnotate =
    !!broadcastData?.annotatorUsernames.includes(loginState.username) ||
    !!broadcastData?.directorUsernames.includes(loginState.username) ||
    hasPermission(loginState.permissions, Perm.CanManageBroadcasts);
  const { data: settingsData } = useQuery(
    getDivisionSettings,
    { slug: slug ?? "" },
    { enabled: !!slug && loginState.loggedIn && mayAnnotate, retry: false },
  );
  // What a game claimed here starts with.
  const claimSettings = settingsData?.divisions.find(
    (d) => d.feedId === activeFeed && d.division === activeDivision,
  );

  if (broadcastLoading) {
    return (
      <div className="broadcast-room">
        <TopBar />
        <div style={{ textAlign: "center", marginTop: 80 }}>
          <Spin size="large" />
        </div>
      </div>
    );
  }

  // A refetch that fails leaves what was read before.
  if (!broadcastData?.broadcast) {
    const missing =
      !broadcastError ||
      ConnectError.from(broadcastError).code === Code.NotFound;
    return (
      <div className="broadcast-room">
        <TopBar />
        <div style={{ textAlign: "center", marginTop: 80 }}>
          {missing ? (
            <Text type="danger">Broadcast not found.</Text>
          ) : (
            <Space direction="vertical">
              <Text type="danger">Couldn&apos;t load this broadcast.</Text>
              <Button
                loading={broadcastFetching}
                onClick={() => refetchBroadcast()}
              >
                Try again
              </Button>
            </Space>
          )}
        </div>
      </div>
    );
  }

  const broadcast = broadcastData.broadcast;
  const currentRound = Math.min(
    Math.max(broadcast.currentRound ?? 1, 1),
    totalRounds,
  );
  const isAnnotator = broadcastData.annotatorUsernames.includes(
    loginState.username,
  );
  const isDirector = broadcastData.directorUsernames.includes(
    loginState.username,
  );
  const canManageBroadcast = hasPermission(
    loginState.permissions,
    Perm.CanManageBroadcasts,
  );

  const slots: BroadcastSlot[] = slotsData?.slots ?? [];

  const doAssign = async (
    slot: BroadcastSlot,
    newDivision: string,
    newRound: number,
    newTableNumber: number,
  ) => {
    const mutate = () =>
      assignSlotMutation.mutate({
        slug: slug ?? "",
        slotName: slot.slotName,
        feedId: activeFeed,
        division: newDivision,
        round: newRound,
        tableNumber: newTableNumber,
      });

    try {
      const current = await callUnaryMethod(transport, getSlotCurrentGame, {
        slug: slug ?? "",
        slotName: slot.slotName,
      });

      if (current.gameUuid && !current.annotationDone) {
        const label = feedLabel(feeds, current.feedId);
        const currentDesc =
          (label && `${label}, `) +
          `round ${current.round}, table ${current.tableNumber}` +
          (current.division ? ` (div ${current.division})` : "");
        modal.confirm({
          title: `Reassign slot "${slot.slotName}"?`,
          content: (
            <span>
              This slot is currently assigned to the{" "}
              <strong>
                {current.player1Name} vs {current.player2Name}
              </strong>{" "}
              game ({currentDesc}). That game might be currently streaming live.
              Are you sure you want to reassign it?
            </span>
          ),
          okText: "Yes, reassign",
          okButtonProps: { danger: true },
          cancelText: "Cancel",
          onOk: mutate,
        });
        return;
      }
    } catch {
      // Not a director or slot not found — fall through and let the server reject if needed.
    }

    mutate();
  };

  const slotsByTable = new Map<number, BroadcastSlot[]>();
  for (const slot of slots) {
    if (slot.feedId !== activeFeed || slot.round !== activeRound) continue;
    if (slot.division !== "" && slot.division !== activeDivision) continue;
    const existing = slotsByTable.get(slot.tableNumber) ?? [];
    existing.push(slot);
    slotsByTable.set(slot.tableNumber, existing);
  }

  const showSlotColumn = slots.length > 0;

  const roundOptions = Array.from({ length: totalRounds }, (_, i) => ({
    value: i + 1,
    label: `Round ${i + 1}`,
  }));

  const pairingsColumns: TableColumnsType<BroadcastRoundGame> = [
    {
      title: "Table",
      dataIndex: "tableNumber",
      key: "tableNumber",
      width: 70,
      render: (n: number) => <Text strong>#{n}</Text>,
    },
    ...(showSlotColumn
      ? [
          {
            title: "Slot",
            key: "slot",
            width: 130,
            render: (_: unknown, row: BroadcastRoundGame) => {
              const rowSlots = slotsByTable.get(row.tableNumber) ?? [];
              if (!isDirector && !canManageBroadcast) {
                return rowSlots.length > 0 ? (
                  <Space size={4} wrap>
                    {rowSlots.map((s) => (
                      <Tag key={s.slotName} color="purple">
                        {s.slotName}
                      </Tag>
                    ))}
                  </Space>
                ) : null;
              }
              const assignedSlotNames = new Set(
                rowSlots.map((s) => s.slotName),
              );
              const movableSlots = slots.filter(
                (s) => !assignedSlotNames.has(s.slotName),
              );
              return (
                <Space size={4} wrap>
                  {rowSlots.map((s) => (
                    <Tag key={s.slotName} color="purple">
                      {s.slotName}
                    </Tag>
                  ))}
                  {movableSlots.length > 0 && (
                    <Popover
                      trigger="click"
                      content={
                        <Space direction="vertical" size={4}>
                          <Text type="secondary" style={{ fontSize: 12 }}>
                            Move slot here:
                          </Text>
                          {movableSlots.map((s) => (
                            <Button
                              key={s.slotName}
                              size="small"
                              onClick={() =>
                                doAssign(
                                  s,
                                  activeDivision,
                                  activeRound,
                                  row.tableNumber,
                                )
                              }
                            >
                              {s.slotName}
                            </Button>
                          ))}
                        </Space>
                      }
                    >
                      <Button size="small" type="dashed">
                        + Assign
                      </Button>
                    </Popover>
                  )}
                </Space>
              );
            },
          } as TableColumnsType<BroadcastRoundGame>[number],
        ]
      : []),
    {
      title: "Players",
      key: "players",
      render: (_, row) => (
        <span>
          {row.player1Name} <Text type="secondary">vs</Text> {row.player2Name}
        </span>
      ),
    },
    {
      title: "Score",
      key: "score",
      width: 120,
      render: (_, row) => {
        if (row.player1Score === 0 && row.player2Score === 0) {
          return <Text type="secondary">—</Text>;
        }
        return (
          <span>
            <AlignedScorePair
              first={row.player1Score}
              second={row.player2Score}
            />
            {row.scoresFinalized && (
              <Tag color="green" style={{ marginLeft: 6 }}>
                Final
              </Tag>
            )}
          </span>
        );
      },
    },
    {
      title: "Annotation",
      key: "annotation",
      width: 200,
      render: (_, row) => {
        if (row.gameUuid) {
          return (
            <Space>
              {!row.scoresFinalized && (
                <Tag color="blue" icon={<PlayCircleOutlined />}>
                  LIVE
                </Tag>
              )}
              <Link to={`/anno/${row.gameUuid}`}>
                <LinkOutlined /> {row.scoresFinalized ? "Review" : "Watch"}
              </Link>
              {row.submitted && (isDirector || canManageBroadcast) && (
                <Popconfirm
                  title="Take this game off the broadcast?"
                  description={`${row.annotatorUsername} submitted it, and keeps it.`}
                  okText="Take it off"
                  onConfirm={() =>
                    removeMutation.mutate({
                      slug: slug ?? "",
                      round: activeRound,
                      tableNumber: row.tableNumber,
                      division: activeDivision,
                      feedId: activeFeed,
                    })
                  }
                >
                  <Button size="small">Take off</Button>
                </Popconfirm>
              )}
            </Space>
          );
        }
        if (isAnnotator || isDirector || canManageBroadcast) {
          return (
            <Popconfirm
              title={`Annotate ${row.player1Name} vs ${row.player2Name}?`}
              description={
                claimSettings &&
                `The game starts as ${gameSettings(claimSettings)}.`
              }
              okText="Claim & annotate"
              onConfirm={() =>
                claimMutation.mutate({
                  slug: slug ?? "",
                  round: activeRound,
                  tableNumber: row.tableNumber,
                  division: activeDivision,
                  feedId: activeFeed,
                })
              }
            >
              <Button
                size="small"
                type="primary"
                loading={
                  claimMutation.isPending &&
                  claimMutation.variables?.tableNumber === row.tableNumber
                }
              >
                Claim &amp; Annotate
              </Button>
            </Popconfirm>
          );
        }
        return <Text type="secondary">Not annotated</Text>;
      },
    },
  ];

  const allStats = statsData?.stats ?? [];

  const tabItems = [
    {
      key: "pairings",
      label: "Pairings",
      children: (
        <>
          <Space style={{ marginTop: 16 }} wrap>
            <FeedPicker feeds={feeds} value={activeFeed} onChange={pickFeed} />
            {(broadcastData.divisions?.length ?? 0) >= 1 && (
              <>
                <Text strong>Division:</Text>
                <Select
                  value={activeDivision}
                  onChange={(val) => {
                    setSelectedDivision(val);
                    setSelectedRound(0);
                  }}
                  options={broadcastData.divisions.map((d) => ({
                    value: d,
                    label: `Division ${d}`,
                  }))}
                  style={{ minWidth: 140 }}
                />
              </>
            )}
            <Text strong>Round:</Text>
            <Select
              value={activeRound}
              onChange={(val) => setSelectedRound(val)}
              options={roundOptions}
              style={{ minWidth: 130 }}
            />
            {activeRound !== currentRound && (
              <Button
                size="small"
                onClick={() => setSelectedRound(currentRound)}
              >
                Jump to current (round {currentRound})
              </Button>
            )}
          </Space>
          <Table<BroadcastRoundGame>
            style={{ marginTop: 16 }}
            rowKey={(r) => `${r.round}-${r.tableNumber}`}
            dataSource={gamesData?.games ?? []}
            columns={pairingsColumns}
            loading={gamesLoading}
            pagination={false}
            size="small"
          />
        </>
      ),
    },
    {
      key: "standings",
      label: "Standings",
      children: (
        <>
          <Space style={{ marginTop: 16 }} wrap>
            <FeedPicker feeds={feeds} value={activeFeed} onChange={pickFeed} />
            {(broadcastData.divisions?.length ?? 0) >= 1 && (
              <>
                <Text strong>Division:</Text>
                <Select
                  value={activeDivision}
                  onChange={(val) => setSelectedDivision(val)}
                  options={broadcastData.divisions.map((d) => ({
                    value: d,
                    label: `Division ${d}`,
                  }))}
                  style={{ minWidth: 140 }}
                />
              </>
            )}
          </Space>
          <StandingsTab players={broadcastData.players ?? []} />
        </>
      ),
    },
    {
      key: "live",
      label: "Live Now",
      children: <LiveNowTab stats={allStats} />,
    },
    {
      key: "recent",
      label: "Recently Completed",
      children: <RecentlyCompletedTab stats={allStats} />,
    },
    {
      key: "archive",
      label: "Archive",
      children: (
        <ArchiveTab
          stats={allGamesData?.stats ?? []}
          totalRounds={totalRounds}
          feeds={feeds}
        />
      ),
    },
    {
      key: "highlights",
      label: "Highlights",
      children: <HighlightsTab stats={allStats} />,
    },
  ];

  return (
    <div className="broadcast-room">
      <TopBar />
      <div style={{ maxWidth: 1200, margin: "0 auto", padding: "24px 16px" }}>
        <Space direction="vertical" size="small" style={{ width: "100%" }}>
          <Space align="center">
            <Title level={2} style={{ marginBottom: 0 }}>
              {broadcast.name}
            </Title>
            {!broadcast.active && <Tag color="default">Archived</Tag>}
            {(isDirector || canManageBroadcast) && (
              <Button
                size="small"
                onClick={() => navigate(`/broadcasts/${slug}/edit`)}
              >
                Edit
              </Button>
            )}
          </Space>
          {broadcast.description && (
            <div className="broadcast-description">
              <ReactMarkdown>{broadcast.description}</ReactMarkdown>
            </div>
          )}
          <BroadcastEvent
            slug={broadcast.slug}
            canLink={isDirector || canManageBroadcast}
            ended={broadcastData.ended}
          />
        </Space>

        {screens.sm ? (
          <Tabs
            activeKey={activeTab}
            onChange={setActiveTab}
            style={{ marginTop: 16 }}
            items={tabItems}
          />
        ) : (
          <div style={{ marginTop: 16 }}>
            <Select
              value={activeTab}
              onChange={setActiveTab}
              style={{ width: "100%", marginBottom: 16 }}
              options={tabItems.map((t) => ({
                value: t.key,
                label: t.label,
              }))}
            />
            {tabItems.find((t) => t.key === activeTab)?.children}
          </div>
        )}

        {(isAnnotator || isDirector || canManageBroadcast) && (
          <BroadcastAnnotatorPanel slug={slug ?? ""} feeds={feeds} />
        )}

        {(isDirector || canManageBroadcast) && (
          <BroadcastDirectorPanel
            broadcast={broadcast}
            annotatorUsernames={broadcastData.annotatorUsernames}
            directorUsernames={broadcastData.directorUsernames}
            tournamentDirectorUsernames={
              broadcastData.tournamentDirectorUsernames
            }
            feeds={feeds}
            activeFeed={activeFeed}
            activeDivision={activeDivision}
            activeRound={activeRound}
          />
        )}
      </div>
    </div>
  );
};
