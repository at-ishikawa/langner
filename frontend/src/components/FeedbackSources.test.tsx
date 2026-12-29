import { describe, it, expect } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { FeedbackSources, notebookPageHref, sourceEntries } from "./FeedbackSources";

const alpha = { name: "Alpha Dictionary", license: "CC BY-SA 4.0", link: "https://alpha.example.org/wiki/x" };
const beta = { name: "Beta Sentences", license: "CC BY 2.0 FR", link: "" };

describe("sourceEntries", () => {
  it("lists fields, examples and roots in card order, skipping the author's own and repeats", () => {
    const entries = sourceEntries({
      fieldSources: { origin: alpha, meaning: alpha, memo: undefined },
      examples: [undefined, beta],
      parts: [
        { origin: "re", type: "prefix" },
        { origin: "glorbare", type: "root", fieldSources: { meaning: alpha, note: beta } },
        { origin: "glorbare", type: "root", fieldSources: { meaning: alpha } },
        { origin: "plimt", fieldSources: { meaning: alpha } },
      ],
    });
    expect(entries.map((e) => e.label)).toEqual([
      "Meaning", "Origin", "Example 2", "Root glorbare", "Root glorbare note", "Root plimt",
    ]);
    expect(sourceEntries({})).toEqual([]);
  });

  it("links the word's notebook page", () => {
    expect(notebookPageHref("nb_1", "keep the kettle warm")).toBe("/notebooks/nb_1?word=keep%20the%20kettle%20warm");
    expect(notebookPageHref("nb_1")).toBe("/notebooks/nb_1");
  });
});

describe("FeedbackSources", () => {
  const wrap = (ui: React.ReactNode) => render(<ChakraProvider value={defaultSystem}>{ui}</ChakraProvider>);

  it("renders nothing without sourced content", () => {
    const { container } = wrap(<FeedbackSources entries={[]} notebookHref="/notebooks/x" />);
    expect(container).toHaveTextContent("");
  });

  it("is collapsed by default and lists sources and the notebook link when opened", async () => {
    const user = userEvent.setup();
    wrap(<FeedbackSources entries={[{ label: "Meaning", source: alpha }, { label: "Example 1", source: beta }]} notebookHref="/notebooks/x?word=y" />);
    const control = screen.getByRole("button", { name: /Sources/ });
    expect(control).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText(/Alpha/)).not.toBeInTheDocument();
    await user.click(control);
    expect(control).toHaveAttribute("aria-expanded", "true");
    const list = screen.getByTestId("feedback-sources-list");
    expect(within(list).getByRole("link", { name: "Alpha Dictionary ↗" })).toHaveAttribute("href", alpha.link);
    expect(within(list).queryByRole("link", { name: /Beta/ })).not.toBeInTheDocument();
    expect(list).toHaveTextContent("Example 1 — Beta Sentences");
    expect(list).not.toHaveTextContent(/CC BY/);
    expect(within(list).getByRole("link", { name: "Licenses: see the notebook ›" })).toHaveAttribute("href", "/notebooks/x?word=y");
    await user.click(control);
    expect(screen.queryByTestId("feedback-sources-list")).not.toBeInTheDocument();
  });
});
