import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import PrivacyPage from "./page";

describe("PrivacyPage", () => {
  it("says what is stored, who receives it and how to delete it", () => {
    render(
      <ChakraProvider value={defaultSystem}>
        <PrivacyPage />
      </ChakraProvider>,
    );
    for (const heading of ["What Langner stores", "Who else receives your data", "Published notebooks", "Deleting your data"]) {
      expect(screen.getByRole("heading", { name: heading })).toBeInTheDocument();
    }
    expect(screen.getByText(/doesn.t store your email address, your name or your photo/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Settings" })).toHaveAttribute("href", "/settings");
  });
});
