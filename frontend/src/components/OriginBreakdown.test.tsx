import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { OriginBreakdown } from "./OriginBreakdown";

// OriginBreakdown is shared by the quiz result card, the Relearn origin card's
// review sheet and the Roots feedback — all revealed states.
describe("OriginBreakdown", () => {
  it("offers a pronunciation for roots and untyped parts, not prefixes or suffixes", () => {
    render(
      <ChakraProvider value={defaultSystem}>
        <OriginBreakdown
          parts={[
            { origin: "pro", type: "prefix", language: "Greek", meaning: "before" },
            { origin: "logos", type: "root", language: "Greek", meaning: "word" },
            { origin: "facere", language: "Latin", meaning: "to make" },
            { origin: "-ion", type: "suffix", language: "Latin", meaning: "act of" },
          ]}
        />
      </ChakraProvider>,
    );
    expect(screen.getAllByTestId("root-pronounce").map((b) => b.getAttribute("aria-label"))).toEqual([
      "Play Greek pronunciation of logos",
      "Play Latin pronunciation of facere",
    ]);
  });

  it("shows no source inline: the feedback card's Sources control lists it", () => {
    render(
      <ChakraProvider value={defaultSystem}>
        <OriginBreakdown
          parts={[
            { origin: "re", type: "prefix", language: "Latin", meaning: "again" },
            {
              origin: "glorbare", type: "root", language: "Latin", meaning: "to gleam",
              fieldSources: { meaning: { name: "Alpha Dictionary", license: "CC BY-SA 4.0", link: "https://alpha.example.org/wiki/glorbare" } },
            },
          ]}
        />
      </ChakraProvider>,
    );
    expect(screen.getByText("glorbare")).toBeInTheDocument();
    expect(screen.queryByText(/Alpha Dictionary/)).not.toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });
});
