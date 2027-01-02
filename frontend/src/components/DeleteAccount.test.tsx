import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { DeleteAccount } from "./DeleteAccount";

const { deleteAccount } = vi.hoisted(() => ({ deleteAccount: vi.fn<(username: string) => Promise<void>>() }));
vi.mock("@/lib/auth", () => ({ deleteAccount }));

function renderIt(onDeleted = vi.fn()) {
  render(
    <ChakraProvider value={defaultSystem}>
      <DeleteAccount username="user_test" onDeleted={onDeleted} />
    </ChakraProvider>,
  );
  return onDeleted;
}

describe("DeleteAccount", () => {
  beforeEach(() => {
    deleteAccount.mockReset();
  });

  it("deletes only once the username is typed, then reports it", async () => {
    deleteAccount.mockResolvedValue();
    const user = userEvent.setup();
    const onDeleted = renderIt();

    await user.click(screen.getByRole("button", { name: "Delete account…" }));
    expect(screen.getByText(/It can.t be undone/)).toBeInTheDocument();
    const del = screen.getByRole("button", { name: "Delete my account" });
    expect(del).toBeDisabled();
    await user.type(screen.getByLabelText(/Type your username/), "user_tes");
    expect(del).toBeDisabled();
    await user.type(screen.getByLabelText(/Type your username/), "t");
    expect(del).toBeEnabled();
    await user.click(del);

    expect(deleteAccount).toHaveBeenCalledWith("user_test");
    expect(onDeleted).toHaveBeenCalledTimes(1);
  });

  it("shows the server's refusal with its code and keeps the account", async () => {
    const refusal =
      "Your account wasn't deleted. You still have notebooks published for everyone: Word Stems. Make them private or delete them on their notebook pages first. (Error ACC-102)";
    deleteAccount.mockRejectedValue(new Error(refusal));
    const user = userEvent.setup();
    const onDeleted = renderIt();

    await user.click(screen.getByRole("button", { name: "Delete account…" }));
    await user.type(screen.getByLabelText(/Type your username/), "user_test");
    await user.click(screen.getByRole("button", { name: "Delete my account" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(refusal);
    expect(onDeleted).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Delete my account" })).toBeEnabled();
  });

  it("Cancel closes the confirmation without deleting", async () => {
    const user = userEvent.setup();
    renderIt();
    await user.click(screen.getByRole("button", { name: "Delete account…" }));
    await user.type(screen.getByLabelText(/Type your username/), "user_test");
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    expect(screen.queryByTestId("delete-account-confirm")).toBeNull();
    expect(deleteAccount).not.toHaveBeenCalled();
  });
});
