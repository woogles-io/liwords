import React, { useMemo, useState, useEffect } from "react";
import { Input, Select, Space, Table, Typography } from "antd";
import type {
  BroadcastFeed,
  BroadcastGameStat,
} from "../../gen/api/proto/broadcast_service/broadcast_service_pb";
import { AlignedScorePair } from "../../shared/score_pair";
import { feedLabel } from "../feeds";
import { GameLink } from "./GameLink";

const { Text } = Typography;

type Props = {
  stats: BroadcastGameStat[];
  totalRounds: number; // of the feed shown
  feeds: BroadcastFeed[];
};

export const ArchiveTab: React.FC<Props> = ({ stats, totalRounds, feeds }) => {
  const [roundFilter, setRoundFilter] = useState<number>(0);
  const [playerFilter, setPlayerFilter] = useState("");
  const [currentPage, setCurrentPage] = useState(1);

  useEffect(() => {
    setCurrentPage(1);
  }, [playerFilter, roundFilter]);

  const filtered = useMemo(() => {
    let rows = stats;
    if (roundFilter > 0) rows = rows.filter((r) => r.round === roundFilter);
    if (playerFilter.trim()) {
      const q = playerFilter.trim().toLowerCase();
      rows = rows.filter(
        (r) =>
          r.player1Name.toLowerCase().includes(q) ||
          r.player2Name.toLowerCase().includes(q),
      );
    }
    return rows;
  }, [stats, roundFilter, playerFilter]);

  // Another feed can have had more.
  const rounds = stats.reduce((n, s) => Math.max(n, s.round), totalRounds);
  const roundOptions = [
    { value: 0, label: "All rounds" },
    ...Array.from({ length: rounds }, (_, i) => ({
      value: i + 1,
      label: `Round ${i + 1}`,
    })),
  ];

  return (
    <div>
      <Space style={{ marginTop: 16, marginBottom: 8 }} wrap>
        <Select
          value={roundFilter}
          onChange={setRoundFilter}
          options={roundOptions}
          style={{ width: 140 }}
        />
        <Input.Search
          placeholder="Filter by player"
          value={playerFilter}
          onChange={(e) => setPlayerFilter(e.target.value)}
          onSearch={setPlayerFilter}
          allowClear
          style={{ width: 200 }}
        />
        <Text type="secondary">{filtered.length} games</Text>
      </Space>
      <Table
        rowKey={(r) => `${r.feedId}-${r.division}-${r.round}-${r.tableNumber}`}
        dataSource={filtered}
        pagination={{
          pageSize: 50,
          current: currentPage,
          onChange: setCurrentPage,
          showSizeChanger: false,
          hideOnSinglePage: true,
        }}
        size="small"
        columns={[
          ...(feeds.length > 1
            ? [
                {
                  title: "Feed",
                  key: "feed",
                  filters: feeds.map((f) => ({
                    text: feedLabel(feeds, f.id),
                    value: f.id,
                  })),
                  onFilter: (id: unknown, r: BroadcastGameStat) =>
                    r.feedId === id,
                  render: (_: unknown, r: BroadcastGameStat) =>
                    feedLabel(feeds, r.feedId),
                },
              ]
            : []),
          {
            title: "Rd",
            dataIndex: "round",
            key: "round",
            align: "right" as const,
            width: 45,
            sorter: (a, b) =>
              a.round !== b.round
                ? a.round - b.round
                : a.tableNumber - b.tableNumber,
            defaultSortOrder: "descend",
          },
          {
            title: "Tbl",
            dataIndex: "tableNumber",
            key: "tableNumber",
            align: "right" as const,
            width: 45,
            render: (n: number) => `#${n}`,
          },
          {
            title: "Went First",
            key: "p1",
            render: (_, r) => {
              const name = r.player1GoesFirst ? r.player1Name : r.player2Name;
              const won = r.player1GoesFirst ? r.winner === 0 : r.winner === 1;
              return <Text strong={won}>{name}</Text>;
            },
          },
          {
            title: "Went Second",
            key: "p2",
            render: (_, r) => {
              const name = r.player1GoesFirst ? r.player2Name : r.player1Name;
              const won = r.player1GoesFirst ? r.winner === 1 : r.winner === 0;
              return <Text strong={won}>{name}</Text>;
            },
          },
          {
            title: "Score",
            key: "score",
            width: 120,
            render: (_, r) => (
              <AlignedScorePair
                first={r.player1Score}
                second={r.player2Score}
              />
            ),
            sorter: (a, b) =>
              Math.max(a.player1Score, a.player2Score) -
              Math.max(b.player1Score, b.player2Score),
          },
          {
            title: "Spread",
            key: "spread",
            align: "right" as const,
            width: 65,
            sorter: (a, b) =>
              Math.abs(a.player1Score - a.player2Score) -
              Math.abs(b.player1Score - b.player2Score),
            render: (_, r) => r.player1Score - r.player2Score,
          },
          {
            title: "Combined",
            key: "combined",
            align: "right" as const,
            width: 80,
            sorter: (a, b) =>
              a.player1Score +
              a.player2Score -
              (b.player1Score + b.player2Score),
            render: (_, r) => r.player1Score + r.player2Score,
          },
          {
            title: "Bingos",
            key: "bingos",
            align: "right" as const,
            width: 65,
            sorter: (a, b) =>
              a.player1Bingos +
              a.player2Bingos -
              (b.player1Bingos + b.player2Bingos),
            render: (_, r) => r.player1Bingos + r.player2Bingos || "—",
          },
          {
            title: "Moves",
            dataIndex: "moveCount",
            key: "moves",
            align: "right" as const,
            width: 60,
            sorter: (a, b) => a.moveCount - b.moveCount,
            render: (n: number) => n || "—",
          },
          {
            title: "",
            key: "link",
            width: 80,
            render: (_, r) =>
              r.gameUuid ? (
                <GameLink gameUuid={r.gameUuid} label="Review" />
              ) : null,
          },
        ]}
      />
    </div>
  );
};
