import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import ExcludedRootFamilies, { EXCLUDED_ROOTS_PAGE_SIZE } from "./ExcludedRootFamilies";
import { quizClient, type RootFamilySummary } from "@/lib/client";

vi.mock("@/lib/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/client")>()),
  quizClient: { resumeRootFamily: vi.fn(), listExcludedRootFamilies: vi.fn() },
}));

const family = (origin: string, language = "Latin", meaning = "to carry") =>
  ({
    key: { notebookId: "roots", origin, language, sense: "" },
    notebookName: "Invented Roots",
    meaning,
    englishForms: [],
  }) as unknown as RootFamilySummary;

const page = (families: RootFamilySummary[], totalCount: number) => ({ families, totalCount }) as never;

function renderList() {
  render(
    <ChakraProvider value={defaultSystem}>
      <ExcludedRootFamilies notebookId="roots" />
    </ChakraProvider>,
  );
}

const show = async () => fireEvent.click(await screen.findByRole("button", { name: "Show" }));

describe("ExcludedRootFamilies", () => {
  beforeEach(() => {
    vi.mocked(quizClient.resumeRootFamily).mockReset();
    vi.mocked(quizClient.listExcludedRootFamilies).mockReset();
  });

  it("shows the total and loads the first page of the notebook's excluded roots", async () => {
    vi.mocked(quizClient.listExcludedRootFamilies).mockResolvedValueOnce(page([family("plimtor", "Greek", "to fear")], 1));
    renderList();

    expect(await screen.findByText("Excluded from the Roots quiz (1)")).toBeInTheDocument();
    expect(quizClient.listExcludedRootFamilies).toHaveBeenCalledWith({
      notebookId: "roots",
      pageSize: EXCLUDED_ROOTS_PAGE_SIZE,
      offset: 0,
    });
    await show();
    expect(screen.getByText("plimtor")).toBeInTheDocument();
    expect(screen.getByText("to fear")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Play Greek pronunciation of plimtor" })).toBeInTheDocument();
  });

  it("loads the next page from the number of roots shown", async () => {
    vi.mocked(quizClient.listExcludedRootFamilies)
      .mockResolvedValueOnce(page([family("glorbare"), family("vexanare")], 3))
      .mockResolvedValueOnce(page([family("skarvus")], 3));
    renderList();
    await show();

    fireEvent.click(screen.getByRole("button", { name: "Show more (1 left)" }));
    expect(await screen.findByText("skarvus")).toBeInTheDocument();
    expect(quizClient.listExcludedRootFamilies).toHaveBeenLastCalledWith({
      notebookId: "roots",
      pageSize: EXCLUDED_ROOTS_PAGE_SIZE,
      offset: 2,
    });
    expect(screen.queryByRole("button", { name: /Show more/ })).not.toBeInTheDocument();
  });

  it("resumes a root only once the server confirmed, and lowers the total", async () => {
    vi.mocked(quizClient.listExcludedRootFamilies).mockResolvedValueOnce(page([family("plimtor", "Greek")], 1));
    vi.mocked(quizClient.resumeRootFamily)
      .mockRejectedValueOnce(new ConnectError("Couldn't resume this root family. (Error RFQ-110)", Code.NotFound))
      .mockResolvedValueOnce({} as never);
    renderList();
    await show();

    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("(Error RFQ-110)");
    expect(screen.getByText("plimtor")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    await waitFor(() => expect(screen.queryByText("plimtor")).not.toBeInTheDocument());
    expect(quizClient.resumeRootFamily).toHaveBeenLastCalledWith({
      key: { notebookId: "roots", origin: "plimtor", language: "Greek", sense: "" },
    });
  });

  it("shows a coded error when the list can't be loaded", async () => {
    vi.mocked(quizClient.listExcludedRootFamilies).mockRejectedValueOnce(
      new ConnectError("Couldn't load the excluded root families. (Error RFQ-109)", Code.Internal),
    );
    renderList();
    expect(await screen.findByRole("alert")).toHaveTextContent("(Error RFQ-109)");
  });

  it("renders nothing when no root is excluded", async () => {
    vi.mocked(quizClient.listExcludedRootFamilies).mockResolvedValueOnce(page([], 0));
    const { container } = render(
      <ChakraProvider value={defaultSystem}>
        <ExcludedRootFamilies notebookId="roots" />
      </ChakraProvider>,
    );
    await waitFor(() => expect(quizClient.listExcludedRootFamilies).toHaveBeenCalled());
    expect(container.textContent).toBe("");
  });
});
