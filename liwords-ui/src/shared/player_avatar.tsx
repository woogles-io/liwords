import React, {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useState,
} from "react";
import { fixedCharAt } from "../utils/cwgame/common";
import "./avatar.scss";
import { Tooltip } from "antd";
import { useBriefProfile } from "../utils/brief_profiles";
import { useSquish } from "./pettable_dog";
import { PlayerInfo } from "../gen/api/proto/ipc/omgwords_pb";

import variables from "../base.module.scss";
const { colorPrimary } = variables;

import petMacondog from "../assets/pet-macondog.gif";

// The bots whose avatar is a dog picture of their own, which a press squishes
// as it does the default bot avatar (macondog).
const dogBots = new Set(["BestBot", "BeginnerBot", "HastyBot"]);

const doNothing = () => {};
export const PettableContext = createContext<{
  isPettable: boolean;
  setPettable: React.Dispatch<React.SetStateAction<boolean>>;
  isPetting: boolean;
  setPetting: React.Dispatch<React.SetStateAction<boolean>>;
}>({
  isPettable: false,
  setPettable: doNothing,
  isPetting: false,
  setPetting: doNothing,
});

export const PettableAvatar = ({ children }: { children: React.ReactNode }) => {
  const [isPettable, setPettable] = useState(false);
  const [isPetting, setPetting] = useState(false);
  const value = useMemo(
    () => ({ isPettable, setPettable, isPetting, setPetting }),
    [isPettable, setPettable, isPetting, setPetting],
  );

  return <PettableContext.Provider value={value} children={children} />;
};

type AvatarProps = {
  player?: Partial<PlayerInfo>;
  avatarUrl?: string;
  username?: string;
  withTooltip?: boolean;
  editable?: boolean;
  icon?: React.ReactNode;
};

// XXX: AvatarProps should probably not be based on game info's struct.
export const PlayerAvatar = (props: AvatarProps) => {
  const { isPetting, setPettable } = useContext(PettableContext);
  // Do not useBriefProfile if avatar_url is explicitly passed in as "".
  const profile = useBriefProfile(props.player?.userId);
  const avatarUrl = props.avatarUrl ?? profile?.avatarUrl;
  const username = props.username ?? profile?.username;
  const squish = useSquish();

  let canPet = false;

  let avatarStyle = {};

  if (props.player?.first) {
    avatarStyle = {
      transform: "rotate(-10deg)",
    };
  }

  if (avatarUrl) {
    let avatarCurrentUrl = avatarUrl;
    if (
      avatarUrl === "https://woogles-prod-assets.s3.amazonaws.com/macondog.png"
    ) {
      canPet = true;
      // TODO: put this in s3
      if (isPetting) avatarCurrentUrl = petMacondog;
    }
    avatarStyle = {
      backgroundImage: `url(${avatarCurrentUrl})`,
    };
  }

  // a picture, not the letter shown when there is none
  const isDog =
    !!avatarUrl &&
    (canPet || dogBots.has(username ?? props.player?.nickname ?? ""));

  useEffect(() => {
    if (canPet) {
      setPettable(true);
      return () => {
        setPettable(false);
      };
    }
  }, [canPet, setPettable]);

  const renderAvatar = (
    <div
      className={isDog ? `player-avatar ${squish.className}` : "player-avatar"}
      style={avatarStyle}
      {...(isDog ? squish.handlers : {})}
    >
      {!avatarUrl && props.icon}
      {!avatarUrl && !props.icon
        ? fixedCharAt(
            profile?.fullName || props.player?.nickname || username || "?",
            0,
            1,
          )
        : ""}
    </div>
  );
  if (!props.withTooltip) {
    return renderAvatar;
  }
  return (
    <Tooltip
      title={props.player?.nickname}
      placement="left"
      mouseEnterDelay={0.1}
      mouseLeaveDelay={0.01}
      color={colorPrimary}
    >
      {renderAvatar}
    </Tooltip>
  );
};
