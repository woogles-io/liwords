import { Select } from "antd";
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

// the dog as the bot picker (lobby/bot_selector.tsx) shows it
const pickerOptions = [
  {
    value: "dog",
    label: (
      <PettableDog
        src="dog.png"
        alt="picker dog"
        onClick={(e) => e.stopPropagation()}
        onMouseDown={(e) => {
          e.preventDefault();
          e.stopPropagation();
        }}
      />
    ),
  },
];

const pet = (dog: HTMLElement) => {
  fireEvent.pointerDown(dog);
  fireEvent.mouseDown(dog);
  expect(dog.classList.contains("petted")).toBe(true);
  fireEvent.pointerUp(dog);
  fireEvent.mouseUp(dog);
  fireEvent.click(dog);
  expect(dog.classList.contains("petted")).toBe(false);
};

it("in an open picker, a press on the dog pets it and picks nothing", () => {
  const onChange = vi.fn();
  const onOpenChange = vi.fn();
  render(
    <Select
      open
      onChange={onChange}
      onOpenChange={onOpenChange}
      options={pickerOptions}
    />,
  );
  const dog = screen.getByAltText("picker dog");
  pet(dog);
  expect(onChange).not.toHaveBeenCalled();
  expect(onOpenChange).not.toHaveBeenCalled();
  // the rest of the option still picks
  fireEvent.click(dog.closest(".ant-select-item-option")!);
  expect(onChange).toHaveBeenCalledTimes(1);
});

it("petting the picked dog leaves the picker shut", () => {
  const onOpenChange = vi.fn();
  const { container } = render(
    <Select value="dog" onOpenChange={onOpenChange} options={pickerOptions} />,
  );
  pet(screen.getByAltText("picker dog"));
  expect(onOpenChange).not.toHaveBeenCalled();
  // the rest of the picker still opens it
  fireEvent.mouseDown(container.querySelector(".ant-select-selector")!);
  expect(onOpenChange).toHaveBeenCalledWith(true);
});
