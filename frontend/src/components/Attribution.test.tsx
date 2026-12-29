import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { ExampleAttribution, FieldSource, SourcesFooter } from "./Attribution";

function wrap(ui: React.ReactNode) {
  return render(<ChakraProvider value={defaultSystem}>{ui}</ChakraProvider>);
}

describe("Attribution", () => {
  it("renders nothing for content without a source", () => {
    const { container } = wrap(
      <>
        <ExampleAttribution />
        <FieldSource />
        <SourcesFooter license="" licenseUrl="" sources={[]} />
      </>,
    );
    expect(container).toHaveTextContent("");
  });

  it("links an example's and a field's source", () => {
    const source = { name: "Alpha Dictionary", license: "CC BY-SA 4.0", link: "https://alpha.example.org/wiki/x" };
    wrap(
      <>
        <ExampleAttribution source={source} />
        <FieldSource source={source} />
      </>,
    );
    expect(screen.getByTestId("example-attribution")).toHaveTextContent("— Alpha Dictionary · CC BY-SA 4.0");
    expect(screen.getByTestId("field-source")).toHaveTextContent("Source: Alpha Dictionary");
    for (const link of screen.getAllByRole("link")) {
      expect(link).toHaveAttribute("href", source.link);
      expect(link).toHaveAttribute("target", "_blank");
    }
  });

  it("lists every source with its license and the notebook's license", () => {
    wrap(
      <SourcesFooter
        license="CC BY-SA 4.0"
        licenseUrl="https://creativecommons.org/licenses/by-sa/4.0/"
        sources={[
          { id: "alpha", name: "Alpha Dictionary", url: "https://alpha.example.org/", license: "CC BY-SA 4.0", licenseUrl: "" },
          { id: "gamma", name: "Gamma Novels", url: "", license: "", licenseUrl: "" },
        ]}
      />,
    );
    expect(screen.getByTestId("notebook-license")).toHaveTextContent("This notebook is licensed under CC BY-SA 4.0.");
    const items = screen.getAllByRole("listitem");
    expect(items.map((li) => li.textContent)).toEqual(["Alpha Dictionary · CC BY-SA 4.0", "Gamma Novels"]);
    expect(screen.getByRole("link", { name: "Alpha Dictionary" })).toHaveAttribute("href", "https://alpha.example.org/");
  });
});
