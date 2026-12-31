import React from "react";
import { App, Button, Popconfirm, Space } from "antd";
import { Link } from "react-router";
import { useMutation } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { reviewSubmission } from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import type {
  BroadcastFeed,
  BroadcastSubmission,
} from "../gen/api/proto/broadcast_service/broadcast_service_pb";
import { flashError } from "../utils/hooks/connect";
import { feedLabel } from "./feeds";
import { tablePlace, tableResult } from "./submissions";

// The games players submitted that need a director to look at them.
export const SubmissionsSection: React.FC<{
  slug: string;
  submissions: BroadcastSubmission[];
  feeds: BroadcastFeed[];
}> = ({ slug, submissions, feeds }) => {
  const { message } = App.useApp();
  const queryClient = useQueryClient();
  const review = useMutation(reviewSubmission, {
    onSuccess: (_, vars) =>
      message.success(vars.approve ? "Added to the broadcast" : "Declined"),
    onError: (e) => flashError(e),
    onSettled: () =>
      ["ListSubmissions", "GetBroadcastGames", "GetBroadcastGameStats"].forEach(
        (methodName) =>
          queryClient.invalidateQueries({
            queryKey: ["connect-query", { methodName }],
          }),
      ),
  });

  if (submissions.length === 0) {
    return (
      <p className="slot-row-detail">
        Nothing is waiting. Players can add their own annotations of this
        event&apos;s games. Those that match the feed are shown at once, and the
        others wait here for you.
      </p>
    );
  }
  return (
    <ul className="submission-rows">
      {submissions.map((s) => {
        const t = s.table;
        if (!t) return null;
        const decide = (approve: boolean) =>
          review.mutate({
            slug,
            gameUuid: s.gameUuid,
            approve,
            replacesGameUuid: t.gameUuid,
          });
        const loading =
          review.isPending && review.variables?.gameUuid === s.gameUuid;
        return (
          <li key={s.gameUuid} className="submission-row">
            <div>
              <div className="slot-row-name">
                {tablePlace(t, feedLabel(feeds, t.feedId))}, from{" "}
                {s.submitterUsername}
              </div>
              <div>{s.reason}</div>
              <div className="slot-row-detail">
                Feed: {tableResult(t)}
                <br />
                Annotation:{" "}
                <Link to={`/anno/${s.gameUuid}`} target="_blank">
                  {tableResult({ ...s, scoresFinalized: true })}
                </Link>
                {t.gameUuid && (
                  <>
                    <br />
                    <Link to={`/anno/${t.gameUuid}`} target="_blank">
                      Shown now
                    </Link>
                    {t.annotatorUsername && `, by ${t.annotatorUsername}`}
                  </>
                )}
              </div>
            </div>
            <Space>
              {t.gameUuid ? (
                <Popconfirm
                  title="Show this annotation instead?"
                  description="The one shown now stays its annotator's, but leaves the broadcast."
                  okText="Replace"
                  onConfirm={() => decide(true)}
                >
                  <Button size="small" type="primary" loading={loading}>
                    Replace the one shown
                  </Button>
                </Popconfirm>
              ) : (
                <Button
                  size="small"
                  type="primary"
                  loading={loading}
                  onClick={() => decide(true)}
                >
                  Approve
                </Button>
              )}
              <Button
                size="small"
                disabled={loading}
                onClick={() => decide(false)}
              >
                Decline
              </Button>
            </Space>
          </li>
        );
      })}
    </ul>
  );
};
