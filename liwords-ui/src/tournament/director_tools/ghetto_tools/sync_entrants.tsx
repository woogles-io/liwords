// Sync an IRL tournament's players and divisions from an entrants list on
// another site. The server plans the changes; this shows them, and sends back
// their fingerprint to apply them.

import { create, MessageInitShape } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Alert, Button, Checkbox, Form, Input, message, Spin } from "antd";
import React, { useCallback, useEffect, useState } from "react";
import {
  SyncedPlayer,
  SyncEntrantsRequestSchema,
  SyncEntrantsResponse,
  SyncEntrantsResponseSchema,
  TournamentService,
} from "../../../gen/api/proto/tournament_service/tournament_service_pb";
import { flashError, useClient } from "../../../utils/hooks/connect";

// The server's MaxDivisionNameLength.
const maxDivisionName = 24;

type SyncRequest = MessageInitShape<typeof SyncEntrantsRequestSchema>;

const plural = (n: number, noun: string) => `${n} ${noun}${n === 1 ? "" : "s"}`;

const rated = (rating: number) => (rating === 0 ? "unrated" : `${rating}`);

const ratingChange = (p: SyncedPlayer) =>
  p.rating === p.oldRating
    ? ""
    : ` (${rated(p.oldRating)} → ${rated(p.rating)})`;

const Change = (props: { title: string; items: string[] }) =>
  props.items.length === 0 ? null : (
    <div style={{ marginBottom: 12 }}>
      <strong>{props.title}</strong>
      <ul style={{ paddingLeft: 24, margin: 0 }}>
        {props.items.map((item, i) => (
          <li key={i}>{item}</li>
        ))}
      </ul>
    </div>
  );

export const countChanges = (r: SyncEntrantsResponse) =>
  r.divisionsCreated.length +
  r.divisionsDeleted.length +
  r.playersAdded.length +
  r.playersMoved.length +
  r.playersRemoved.length +
  r.ratingsChanged.length;

export const SyncChanges = ({ plan }: { plan: SyncEntrantsResponse }) => (
  <>
    {countChanges(plan) === 0 && (
      <p>Players and divisions already match the entrants list.</p>
    )}
    <Change
      title={`Create ${plural(plan.divisionsCreated.length, "division")}`}
      items={plan.divisionsCreated}
    />
    <Change
      title={`Delete ${plural(plan.divisionsDeleted.length, "division")}`}
      items={plan.divisionsDeleted}
    />
    <Change
      title={`Remove ${plural(plan.playersRemoved.length, "player")}`}
      items={plan.playersRemoved.map((p) => `${p.name} (${p.division})`)}
    />
    <Change
      title={`Move ${plural(plan.playersMoved.length, "player")}`}
      items={plan.playersMoved.map(
        (p) => `${p.name}: ${p.oldDivision} → ${p.division}${ratingChange(p)}`,
      )}
    />
    <Change
      title={`Add ${plural(plan.playersAdded.length, "player")}`}
      items={plan.playersAdded.map(
        (p) => `${p.name} (${rated(p.rating)}) → ${p.division}`,
      )}
    />
    <Change
      title={`Change ${plural(plan.ratingsChanged.length, "rating")}`}
      items={plan.ratingsChanged.map((p) => `${p.name}${ratingChange(p)}`)}
    />
    {plan.divisionsRepaired.length > 0 && (
      <Alert
        type="warning"
        showIcon
        style={{ marginBottom: 12 }}
        message={`These divisions already have pairings, which will be made again: ${plan.divisionsRepaired.join(
          ", ",
        )}`}
      />
    )}
    {plan.notes.map((n, i) => (
      <Alert
        key={i}
        type="info"
        showIcon
        style={{ marginBottom: 12 }}
        message={n}
      />
    ))}
    <Change
      title="Added by hand, so left alone"
      items={plan.playersKept.map((p) => `${p.name} (${p.division})`)}
    />
  </>
);

export const SyncEntrants = (props: { tournamentID: string }) => {
  const tClient = useClient(TournamentService);
  const [loading, setLoading] = useState(true);
  const [source, setSource] = useState("");
  // Choosing what to sync, rather than syncing as last time.
  const [settingUp, setSettingUp] = useState(false);
  // The changes shown, and the request that they are the answer to.
  const [plan, setPlan] = useState<SyncEntrantsResponse>();
  const [request, setRequest] = useState<SyncRequest>({});
  // The director's choices. The plan is out of date once they are edited.
  const [lists, setLists] = useState<SyncEntrantsResponse["lists"]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [renamed, setRenamed] = useState<{ [key: string]: string }>({});
  const [edited, setEdited] = useState(false);

  const show = useCallback((resp: SyncEntrantsResponse, req: SyncRequest) => {
    setPlan(resp);
    setRequest(req);
    setSelected(resp.lists.filter((l) => l.selected).map((l) => l.url));
    setEdited(false);
  }, []);

  const preview = useCallback(
    async (req: SyncRequest) => {
      setLoading(true);
      try {
        const resp = await tClient.syncEntrants({
          ...req,
          id: props.tournamentID,
        });
        show(resp, req);
        return resp;
      } catch (e) {
        flashError(e);
      } finally {
        setLoading(false);
      }
    },
    [props.tournamentID, show, tClient],
  );

  // The answer is empty if the tournament isn't synced from anywhere yet.
  useEffect(() => {
    let current = true;
    tClient
      .syncEntrants({ id: props.tournamentID })
      .then((resp) => {
        if (!current) {
          return;
        }
        if (resp.source) {
          show(resp, {});
          setSource(resp.source);
        } else {
          setSettingUp(true);
        }
      })
      .catch((e) => {
        if (current) {
          setSettingUp(true);
          flashError(e);
        }
      })
      .finally(() => {
        if (current) {
          setLoading(false);
        }
      });
    return () => {
      current = false;
    };
  }, [props.tournamentID, show, tClient]);

  const lookUp = async () => {
    setPlan(undefined);
    setRenamed({});
    const resp = await preview({ source });
    if (resp) {
      setLists(resp.lists);
    }
  };

  const updatePreview = () =>
    preview({
      source: request.source,
      listUrls: selected,
      divisionNames: renamed,
    });

  const apply = async () => {
    if (!plan) {
      return;
    }
    setLoading(true);
    try {
      const resp = await tClient.syncEntrants({
        ...request,
        id: props.tournamentID,
        fingerprint: plan.fingerprint,
      });
      if (!resp.applied) {
        show(resp, request);
        message.warning({
          content:
            "The entrants or the tournament changed in the meantime, so nothing was done. Check the new list of changes.",
          duration: 8,
        });
        return;
      }
      message.info({ content: "Entrants synced", duration: 3 });
      setSettingUp(false);
      show(
        create(SyncEntrantsResponseSchema, {
          source: resp.source,
          eventName: resp.eventName,
          lastSynced: resp.lastSynced,
          playersKept: resp.playersKept,
        }),
        {},
      );
    } catch (e) {
      flashError(e);
    } finally {
      setLoading(false);
    }
  };

  return (
    <Spin spinning={loading}>
      {settingUp ? (
        <Form onFinish={lookUp} layout="vertical">
          <Form.Item label="Address of the entrants list">
            <Input
              value={source}
              onChange={(e) => setSource(e.target.value)}
              placeholder="https://www.cross-tables.com/entrants/17107"
            />
          </Form.Item>
          <Form.Item>
            <Button
              htmlType="submit"
              type={plan ? "default" : "primary"}
              disabled={loading || !source.trim()}
            >
              Look up
            </Button>
          </Form.Item>
        </Form>
      ) : (
        plan && (
          <p>
            Synced from{" "}
            <a href={plan.source} target="_blank" rel="noreferrer">
              {plan.source}
            </a>
            {plan.lastSynced &&
              `, last on ${timestampDate(plan.lastSynced).toLocaleString()}`}
            .{" "}
            <Button
              type="link"
              size="small"
              onClick={() => {
                setSettingUp(true);
                setPlan(undefined);
              }}
            >
              Change
            </Button>
          </p>
        )
      )}
      {plan && (
        <>
          <h4>{plan.eventName}</h4>
          {settingUp && lists.length > 1 && (
            <Checkbox.Group
              value={selected}
              onChange={(v) => {
                setSelected(v as string[]);
                setEdited(true);
              }}
              style={{ flexDirection: "column", marginBottom: 16 }}
              options={lists.map((l) => ({
                value: l.url,
                label: `${l.label} (${plural(l.entrants, "player")})`,
              }))}
            />
          )}
          {settingUp &&
            plan.divisions.map((d) => (
              <Form.Item
                key={d.key}
                label={`${d.label}, ${plural(d.entrants, "player")}`}
                labelCol={{ span: 24 }}
                style={{ marginBottom: 8 }}
              >
                <Input
                  addonBefore="Division"
                  value={renamed[d.key] ?? d.name}
                  maxLength={maxDivisionName}
                  onChange={(e) => {
                    setRenamed((n) => ({ ...n, [d.key]: e.target.value }));
                    setEdited(true);
                  }}
                />
              </Form.Item>
            ))}
          {edited ? (
            <Button
              type="primary"
              onClick={updatePreview}
              disabled={loading || selected.length === 0}
            >
              Update the list of changes
            </Button>
          ) : (
            <>
              <SyncChanges plan={plan} />
              {(countChanges(plan) > 0 || settingUp) && (
                <Button
                  type="primary"
                  danger={
                    plan.divisionsDeleted.length + plan.playersRemoved.length >
                    0
                  }
                  onClick={apply}
                  disabled={loading}
                >
                  {countChanges(plan) > 0
                    ? "Apply these changes"
                    : "Sync from this list"}
                </Button>
              )}
            </>
          )}
        </>
      )}
    </Spin>
  );
};
