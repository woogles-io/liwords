import React, { useState } from "react";

// A dog can be petted the way the loading dog is (index.html): a press
// squishes it down onto its feet while held, and it springs back when let go.
// The squish is all it does. Give an element the class and the handlers this
// returns to make it squish like one.
export const useSquish = () => {
  const [petted, setPetted] = useState(false);
  const letGo = () => setPetted(false);
  return {
    className: petted ? "pettable-dog petted" : "pettable-dog",
    handlers: {
      onPointerDown: () => setPetted(true),
      onPointerUp: letGo,
      onPointerCancel: letGo,
      onPointerLeave: letGo,
    },
  };
};

// A dog picture.
export const PettableDog = (
  props: React.ImgHTMLAttributes<HTMLImageElement>,
) => {
  const squish = useSquish();
  const className = [squish.className, props.className]
    .filter(Boolean)
    .join(" ");

  return (
    <img
      {...props}
      className={className}
      draggable={false}
      {...squish.handlers}
    />
  );
};
