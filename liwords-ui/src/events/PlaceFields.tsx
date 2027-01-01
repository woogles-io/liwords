import { useState } from "react";
import { Button, Input, InputNumber, Space } from "antd";
import { EventPicker } from "./EventPicker";
import { GamePlace, lastPlace } from "./events";

type Props = {
  value?: GamePlace;
  onChange?: (value: GamePlace | undefined) => void;
};

// The event a game was played in, with its division and round. Works as the
// child of a Form.Item.
export const PlaceFields = ({ value, onChange }: Props) => {
  const [picking, setPicking] = useState(false);
  const [last] = useState(lastPlace);

  return (
    <div className="place-fields">
      {value ? (
        <Space direction="vertical" style={{ width: "100%" }}>
          <Space wrap>
            <strong>{value.event.name}</strong>
            <Button size="small" onClick={() => setPicking(true)}>
              Change
            </Button>
            <Button size="small" onClick={() => onChange?.(undefined)}>
              Clear
            </Button>
          </Space>
          <Space wrap>
            <Input
              value={value.division}
              onChange={(e) =>
                onChange?.({ ...value, division: e.target.value })
              }
              addonBefore="Division"
              aria-label="Division"
              maxLength={50}
              style={{ width: 170 }}
            />
            <InputNumber
              value={value.round || null}
              onChange={(n) => onChange?.({ ...value, round: n ?? 0 })}
              addonBefore="Round"
              aria-label="Round"
              min={1}
              max={200}
              precision={0}
              style={{ width: 140 }}
            />
          </Space>
        </Space>
      ) : (
        <Space wrap>
          <Button onClick={() => setPicking(true)}>Find the event</Button>
          {last && (
            <Button
              type="dashed"
              onClick={() => onChange?.({ ...last, round: 0 })}
            >
              Use {last.event.name}
            </Button>
          )}
        </Space>
      )}
      <EventPicker
        open={picking}
        onClose={() => setPicking(false)}
        onPick={({ uuid, slug, name }) => {
          setPicking(false);
          onChange?.({
            event: { uuid, slug, name },
            division: value?.division ?? "",
            round: value?.round ?? 0,
          });
        }}
      />
    </div>
  );
};
