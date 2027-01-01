import React, { useRef, useState } from "react";
import { Button, CloseButton, TextInput } from "@mantine/core";

type Props = {
  label: string;
  placeholder: string;
  submit: string;
  // What was searched for, or "" when the search is cleared.
  onSearch: (text: string) => void;
};

export const SearchBox = ({ label, placeholder, submit, onSearch }: Props) => {
  const [typed, setTyped] = useState("");
  const input = useRef<HTMLInputElement>(null);
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        onSearch(typed.trim());
      }}
    >
      <TextInput
        ref={input}
        aria-label={label}
        placeholder={placeholder}
        value={typed}
        onChange={(e) => setTyped(e.currentTarget.value)}
        rightSection={
          !typed ? (
            // Keeps the X's room, so that the box doesn't grow with it.
            <span />
          ) : (
            <CloseButton
              size="sm"
              aria-label="Clear the search"
              onClick={() => {
                setTyped("");
                onSearch("");
                input.current?.focus();
              }}
            />
          )
        }
      />
      <Button type="submit" variant="default" disabled={!typed.trim()}>
        {submit}
      </Button>
    </form>
  );
};
