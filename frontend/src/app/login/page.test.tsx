import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import LoginPage from "./page";

const params = vi.hoisted(() => ({ value: new URLSearchParams() }));
vi.mock("next/navigation", () => ({ useSearchParams: () => params.value }));

function renderPage(query: string) {
  params.value = new URLSearchParams(query);
  render(
    <ChakraProvider value={defaultSystem}>
      <LoginPage />
    </ChakraProvider>,
  );
}

describe("LoginPage", () => {
  it("links the privacy policy", () => {
    renderPage("");
    expect(screen.getByRole("link", { name: "privacy policy" })).toHaveAttribute("href", "/privacy");
    expect(screen.queryByText("Your account and its data were deleted.")).toBeNull();
  });

  it("confirms a deleted account after Settings → Delete account", () => {
    renderPage("deleted=1");
    expect(screen.getByRole("status")).toHaveTextContent("Your account and its data were deleted.");
  });
});
