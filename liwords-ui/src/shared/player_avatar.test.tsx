import { fireEvent, render } from "@testing-library/react";
import { PlayerAvatar } from "./player_avatar";

const avatar = (username: string, avatarUrl: string) =>
  render(
    <PlayerAvatar username={username} avatarUrl={avatarUrl} />,
  ).container.querySelector(".player-avatar") as HTMLElement;

it("squishes a dog bot's avatar while held", () => {
  for (const dog of [
    avatar("BestBot", "https://example.com/best.png"),
    avatar(
      "SomeBot",
      "https://woogles-prod-assets.s3.amazonaws.com/macondog.png",
    ),
  ]) {
    fireEvent.pointerDown(dog);
    expect(dog.classList.contains("petted")).toBe(true);
    fireEvent.pointerUp(dog);
    expect(dog.classList.contains("petted")).toBe(false);
  }
});

it("leaves other avatars, and a dog bot with no picture, alone", () => {
  for (const other of [
    avatar("someone", "https://example.com/someone.png"),
    avatar("BestBot", ""),
  ]) {
    fireEvent.pointerDown(other);
    expect(other.classList.contains("pettable-dog")).toBe(false);
    expect(other.classList.contains("petted")).toBe(false);
  }
});
