import React, { useEffect, useState } from "react";
import { useBriefProfile } from "../utils/brief_profiles";
import { ConfigProvider, Tooltip } from "antd";
import { BADGE_DESCRIPTIONS } from "../gen/badges";
import { useSquish } from "../shared/pettable_dog";

const imageCache: Record<string, string> = {}; // Local cache

// The badges whose picture is a dog, which can be petted.
const dogBadges = new Set([
  "Afghan",
  "Basset Hound",
  "Beagle",
  "Chihuahua",
  "Collie",
  "Corgi",
  "Dachshund",
  "Dalmatian",
  "Golden Retriever",
  "Greyhound",
  "Most Social",
  "OG Team",
  "Pug",
  "Shar-Pei",
  "Woogles",
]);

const getImage = async (badgeCode: string): Promise<string | null> => {
  try {
    const name = badgeCode.toLowerCase().replaceAll(" ", "_");

    // Check if the image is already cached
    if (imageCache[name]) {
      return imageCache[name]; // Return cached value
    }

    // Dynamically import the image
    const imageModule = await import(`../assets/badges/${name}.png`);
    const imageUrl = imageModule.default;

    // Store in cache
    imageCache[name] = imageUrl;

    return imageUrl;
  } catch (error) {
    console.error(`Failed to load image: ${badgeCode}`, error);
    return null;
  }
};

interface BadgeProps {
  name: string;
  width: number;
}

export const Badge: React.FC<BadgeProps> = ({ name, width }) => {
  const [imgSrc, setImgSrc] = useState<string | null>(null);
  const squish = useSquish();

  useEffect(() => {
    getImage(name).then(setImgSrc);
  }, [name]);

  if (!imgSrc) return <span>Loading...</span>;

  const dog = dogBadges.has(name);
  return (
    <img
      src={imgSrc}
      alt={name}
      width={width}
      className={dog ? squish.className : undefined}
      {...(dog && { ...squish.handlers, draggable: false })}
    />
  );
};

interface DisplayUserBadgeProps {
  uuid?: string;
}

export const DisplayUserBadges: React.FC<DisplayUserBadgeProps> = ({
  uuid,
}) => {
  const briefProfile = useBriefProfile(uuid);
  return (
    <ConfigProvider
      theme={{
        components: {
          Tooltip: {
            colorBgSpotlight: "rgba(0, 0, 0, 0)",
            boxShadowSecondary: "none",
          },
        },
      }}
    >
      {briefProfile &&
        briefProfile.badgeCodes.map((bc) => (
          <Tooltip
            key={`${uuid}_badge_${bc}`}
            title={
              <div className="userbadge-tooltip">
                <Badge width={40} name={bc} />
                <div
                  style={{ width: 272, flexShrink: 0, alignSelf: "stretch" }}
                >
                  {BADGE_DESCRIPTIONS[bc]}
                </div>
              </div>
            }
          >
            {/* laid out as the title circle is (display_title.tsx), so the
                two line up wherever they sit, in a flex row too */}
            <span
              style={{
                alignItems: "center",
                display: "inline-flex",
                marginLeft: 8,
                verticalAlign: "middle",
              }}
            >
              <Badge width={20} name={bc} />
            </span>
          </Tooltip>
        ))}
    </ConfigProvider>
  );
};
