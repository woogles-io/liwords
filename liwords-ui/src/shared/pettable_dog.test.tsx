import { fireEvent, render, screen } from "@testing-library/react";
import { PettableDog } from "./pettable_dog";

it("squishes while held and springs back when let go", () => {
  render(<PettableDog src="dog.png" alt="dog" className="woogles" />);
  const dog = screen.getByAltText("dog");
  expect(dog.className).toBe("pettable-dog woogles");
  for (const letGo of [
    fireEvent.pointerUp,
    fireEvent.pointerCancel,
    fireEvent.pointerLeave,
  ]) {
    fireEvent.pointerDown(dog);
    expect(dog.classList.contains("petted")).toBe(true);
    letGo(dog);
    expect(dog.classList.contains("petted")).toBe(false);
  }
});
