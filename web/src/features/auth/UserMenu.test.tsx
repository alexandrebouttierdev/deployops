import { screen, waitFor } from "@testing-library/react";
import { callsTo, errorResponse, mockApi, renderRoute } from "@/test/render";

describe("UserMenu", () => {
  it("signs out, forgets the session and shows the sign-in page", async () => {
    let signedIn = true;
    const fetchMock = mockApi({
      "POST /api/v1/auth/logout": () => {
        signedIn = false;
        return new Response(null, { status: 204 });
      },
    });
    const { user, router, queryClient } = renderRoute("/settings");

    await user.click(await screen.findByRole("button", { name: "Se déconnecter" }));

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    expect(router.state.location.search).toBe("");
    expect(signedIn).toBe(false);
    expect(callsTo(fetchMock, "POST", "/api/v1/auth/logout")[0]?.credentials).toBe("include");
    expect(queryClient.getQueryData(["auth", "me"])).toBeNull();
    expect(queryClient.getQueryData(["system", "readiness"])).toBeUndefined();
    expect(await screen.findByRole("button", { name: "Se connecter" })).toBeInTheDocument();
  });

  it("reports a failed sign-out", async () => {
    mockApi({ "POST /api/v1/auth/logout": () => errorResponse(500, "INTERNAL_ERROR") });
    const { user, router } = renderRoute("/");

    await user.click(await screen.findByRole("button", { name: "Se déconnecter" }));

    expect(await screen.findByText("La déconnexion a échoué. Réessayez.")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/");
  });
});
