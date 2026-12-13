import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { PdfPreviewModal } from "./PdfPreviewModal";

vi.mock("@/lib/client", () => ({
  notebookClient: { exportNotebookPDF: vi.fn(() => new Promise(() => {})) },
}));

describe("PdfPreviewModal", () => {
  it("puts Download on the left of Close", async () => {
    render(
      <ChakraProvider value={defaultSystem}>
        <PdfPreviewModal notebookId="idioms" isOpen onClose={vi.fn()} />
      </ChakraProvider>,
    );
    await screen.findByText("PDF Preview");
    const names = screen.getAllByRole("button").map((b) => b.textContent);
    expect(names.indexOf("Download")).toBeGreaterThanOrEqual(0);
    expect(names.indexOf("Download")).toBeLessThan(names.indexOf("Close"));
  });
});
