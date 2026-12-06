import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { ConceptCard } from "./ConceptCard";
import type { SemanticConcept } from "@/lib/client";

describe("ConceptCard", () => {
  it("offers each member root's pronunciation in its own language", () => {
    const concept = {
      conceptKey: "write",
      meaning: "to write",
      note: "",
      members: [
        { origin: { origin: "scribere", language: "Latin" }, sessionTitle: "" },
        { origin: { origin: "graphein", language: "Greek" }, sessionTitle: "" },
      ],
      outgoingRelations: [],
    } as unknown as SemanticConcept;
    render(
      <ChakraProvider value={defaultSystem}>
        <ConceptCard concept={concept} />
      </ChakraProvider>,
    );
    expect(screen.getByRole("button", { name: "Play Latin pronunciation of scribere" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Play Greek pronunciation of graphein" })).toBeInTheDocument();
  });
});
