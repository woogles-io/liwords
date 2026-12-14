import { Dropdown, Select } from "antd";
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

it("a press on a dog in a clickable row pets it, and the row stays put", () => {
  const onRowClick = vi.fn();
  render(
    <div onClick={onRowClick}>
      <PettableDog src="dog.png" alt="row dog" />
      <span>the rest of the row</span>
    </div>,
  );
  pet(screen.getByAltText("row dog"));
  expect(onRowClick).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("the rest of the row"));
  expect(onRowClick).toHaveBeenCalledTimes(1);
});

it("a press on a dog in a link pets it, and goes nowhere", () => {
  render(
    <a href="/there">
      <PettableDog src="dog.png" alt="link dog" />
    </a>,
  );
  const dog = screen.getByAltText("link dog");
  const click = new MouseEvent("click", { bubbles: true, cancelable: true });
  fireEvent.pointerDown(dog);
  fireEvent.pointerUp(dog);
  dog.dispatchEvent(click);
  expect(click.defaultPrevented).toBe(true);
});

it("a press on a dog in a menu's opener pets it, and opens no menu", () => {
  const onOpenChange = vi.fn();
  render(
    <Dropdown
      trigger={["click"]}
      onOpenChange={onOpenChange}
      menu={{ items: [{ key: "pet", label: "Pet" }] }}
    >
      <span>
        <span>someone</span>
        <PettableDog src="dog.png" alt="menu dog" />
      </span>
    </Dropdown>,
  );
  pet(screen.getByAltText("menu dog"));
  expect(onOpenChange).not.toHaveBeenCalled();
  // the name still opens it
  fireEvent.click(screen.getByText("someone"));
  expect(onOpenChange).toHaveBeenCalledWith(true, expect.anything());
});
