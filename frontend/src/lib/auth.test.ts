import { describe, it, expect, vi, afterEach } from "vitest";
import { deleteAccount } from "./auth";
import { getAccessToken, setAccessToken } from "./authToken";

describe("deleteAccount", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("sends DELETE /auth/account with the username and the bearer, then drops the token", async () => {
    setAccessToken("token-1");
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    await deleteAccount("user_test");

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toMatch(/\/auth\/account$/);
    expect(init.method).toBe("DELETE");
    expect(init.headers.Authorization).toBe("Bearer token-1");
    expect(JSON.parse(init.body)).toEqual({ username: "user_test" });
    expect(getAccessToken()).toBeNull();
  });

  it("throws the server's message and keeps the token when the account isn't deleted", async () => {
    setAccessToken("token-1");
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response("Your account wasn't deleted. The username doesn't match. Type your username exactly as shown. (Error ACC-101)\n", { status: 400 }),
      ),
    );

    await expect(deleteAccount("someone")).rejects.toThrow("(Error ACC-101)");
    expect(getAccessToken()).toBe("token-1");
  });
});
