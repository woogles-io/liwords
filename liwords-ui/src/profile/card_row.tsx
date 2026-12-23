import React, { useCallback, useEffect, useRef, useState } from "react";
import { LeftOutlined, RightOutlined } from "@ant-design/icons";
import { ActionIcon } from "@mantine/core";

type Props = {
  label: string;
  className?: string;
  rows?: number;
  children: React.ReactNode;
};

// A row of cards that scrolls sideways: by touch, trackpad or keyboard as the
// browser does it, and by a screenful with the arrows.
export const CardRow = ({ label, className, rows = 1, children }: Props) => {
  const list = useRef<HTMLDivElement>(null);
  const [more, setMore] = useState({ left: false, right: false });

  const measure = useCallback(() => {
    const el = list.current;
    if (!el) return;
    // A pixel of slack: scrollLeft can be a fraction.
    const left = el.scrollLeft > 1;
    const right = el.scrollLeft + el.clientWidth < el.scrollWidth - 1;
    setMore((was) =>
      was.left === left && was.right === right ? was : { left, right },
    );
  }, []);

  const count = React.Children.count(children);
  useEffect(() => {
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, [measure, count, rows]);

  const page = (direction: number) => {
    const el = list.current;
    el?.scrollBy({ left: direction * el.clientWidth, behavior: "smooth" });
  };

  return (
    <div className={`card-row ${className ?? ""}`}>
      <div
        className="card-row-list"
        ref={list}
        onScroll={measure}
        role="group"
        aria-label={label}
        tabIndex={0}
        style={{ gridTemplateRows: `repeat(${rows}, auto)` }}
      >
        {children}
      </div>
      {more.left && (
        <ActionIcon
          className="card-row-arrow left"
          variant="default"
          radius="xl"
          size="lg"
          aria-label={`${label}: previous`}
          onClick={() => page(-1)}
        >
          <LeftOutlined />
        </ActionIcon>
      )}
      {more.right && (
        <ActionIcon
          className="card-row-arrow right"
          variant="default"
          radius="xl"
          size="lg"
          aria-label={`${label}: next`}
          onClick={() => page(1)}
        >
          <RightOutlined />
        </ActionIcon>
      )}
    </div>
  );
};
