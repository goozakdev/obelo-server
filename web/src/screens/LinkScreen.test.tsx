import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes, useNavigate } from "react-router-dom";
import { renderWithAuth } from "../test/renderWithAuth";
import { ApiError } from "../api/client";

// LinkScreen — the phone's half of the Device authorization grant (ADR-0036).
// The apiClient is the one seam; everything else is real, including the router,
// so the /link/:code path parameter is exercised rather than assumed.
//
// The rule under test (ADR-0036, 2026-12-04 amendment): a code in the URL only
// PREFILLS the input. Nothing is approved until the user submits the code, sees
// the requesting device and the account on a confirm view, and presses approve.

const { approveDeviceCode, previewDeviceCode } = vi.hoisted(() => ({
  approveDeviceCode: vi.fn(),
  previewDeviceCode: vi.fn(),
}));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      approveDeviceCode: (...a: unknown[]) => approveDeviceCode(...a),
      previewDeviceCode: (...a: unknown[]) => previewDeviceCode(...a),
    },
  };
});

import LinkScreen from "./LinkScreen";

function renderAt(path: string) {
  return renderWithAuth(
    <Routes>
      <Route path="/link/:code?" element={<LinkScreen />} />
    </Routes>,
    { initialEntries: [path] },
  );
}

const tv = { device: { name: "Living Room TV", platform: "tvos" } };

beforeEach(() => {
  approveDeviceCode.mockReset();
  previewDeviceCode.mockReset();
});

describe("LinkScreen", () => {
  it("never approves, or even looks up, a code that merely arrives in the URL", async () => {
    previewDeviceCode.mockResolvedValue(tv);
    approveDeviceCode.mockResolvedValue(tv);

    renderAt("/link/K7R9");

    // Prefilled, waiting for a person.
    expect(screen.getByTestId("link-screen")).toBeInTheDocument();
    expect(screen.getByTestId("link-code")).toHaveValue("K7R9");
    // Give any mount-time effect a chance to (wrongly) fire.
    await act(async () => {});
    expect(approveDeviceCode).not.toHaveBeenCalled();
    expect(previewDeviceCode).not.toHaveBeenCalled();
  });

  it("shows the device and the account on a confirm view, and approves only on the button", async () => {
    previewDeviceCode.mockResolvedValue(tv);
    approveDeviceCode.mockResolvedValue(tv);

    renderAt("/link/K7R9");
    await userEvent.click(screen.getByTestId("link-submit"));

    await waitFor(() => expect(screen.getByTestId("link-confirm")).toBeInTheDocument());
    expect(previewDeviceCode).toHaveBeenCalledWith("K7R9");
    expect(screen.getByTestId("link-confirm-device")).toHaveTextContent("Living Room TV");
    expect(screen.getByTestId("link-confirm-device")).toHaveTextContent("tvos");
    expect(screen.getByTestId("link-confirm-account")).toHaveTextContent("operator");
    // Looking is not approving.
    expect(approveDeviceCode).not.toHaveBeenCalled();

    await userEvent.click(screen.getByTestId("link-confirm-approve"));

    await waitFor(() => expect(screen.getByTestId("link-approved")).toBeInTheDocument());
    expect(approveDeviceCode).toHaveBeenCalledTimes(1);
    expect(approveDeviceCode).toHaveBeenCalledWith("K7R9");
    expect(screen.getByTestId("link-approved-device")).toHaveTextContent("Living Room TV");
  });

  it("cancelling the confirm view approves nothing and returns to the code entry", async () => {
    previewDeviceCode.mockResolvedValue(tv);

    renderAt("/link/K7R9");
    await userEvent.click(screen.getByTestId("link-submit"));
    await waitFor(() => expect(screen.getByTestId("link-confirm")).toBeInTheDocument());

    await userEvent.click(screen.getByTestId("link-confirm-cancel"));

    expect(screen.getByTestId("link-screen")).toBeInTheDocument();
    expect(approveDeviceCode).not.toHaveBeenCalled();
  });

  it("asks for the code when there isn't one in the URL", async () => {
    previewDeviceCode.mockResolvedValue({ device: { name: "Bedroom TV", platform: "tvos" } });
    approveDeviceCode.mockResolvedValue({ device: { name: "Bedroom TV", platform: "tvos" } });

    renderAt("/link");

    expect(screen.getByTestId("link-screen")).toBeInTheDocument();
    expect(previewDeviceCode).not.toHaveBeenCalled();

    await userEvent.type(screen.getByTestId("link-code"), "K7R9");
    await userEvent.click(screen.getByTestId("link-submit"));
    await waitFor(() => expect(screen.getByTestId("link-confirm")).toBeInTheDocument());
    await userEvent.click(screen.getByTestId("link-confirm-approve"));

    await waitFor(() => expect(screen.getByTestId("link-approved")).toBeInTheDocument());
    expect(approveDeviceCode).toHaveBeenCalledWith("K7R9");
  });

  it("shows the server's message when the code is rejected", async () => {
    previewDeviceCode.mockRejectedValue(
      new ApiError(404, "INVALID_USER_CODE", "that code is not valid; check the code on your TV"),
    );

    renderAt("/link/ZZZZ");
    await userEvent.click(screen.getByTestId("link-submit"));

    await waitFor(() => expect(screen.getByTestId("link-error")).toBeInTheDocument());
    expect(screen.getByTestId("link-error")).toHaveTextContent("that code is not valid");
    // Failure falls back to the entry form rather than a dead end — the code on
    // the TV is still live, and retyping it is the whole recovery.
    expect(screen.getByTestId("link-code")).toBeInTheDocument();
    expect(approveDeviceCode).not.toHaveBeenCalled();
  });

  it("surfaces the rate limit rather than looking broken", async () => {
    previewDeviceCode.mockRejectedValue(
      new ApiError(429, "TOO_MANY_ATTEMPTS", "too many incorrect codes; wait a few minutes and try again"),
    );

    renderAt("/link/ZZZZ");
    await userEvent.click(screen.getByTestId("link-submit"));

    await waitFor(() => expect(screen.getByTestId("link-error")).toBeInTheDocument());
    expect(screen.getByTestId("link-error")).toHaveTextContent("too many incorrect codes");
  });

  it("shows the server's message when the approval itself is refused", async () => {
    previewDeviceCode.mockResolvedValue(tv);
    approveDeviceCode.mockRejectedValue(
      new ApiError(404, "INVALID_USER_CODE", "that code is not valid; check the code on your TV"),
    );

    renderAt("/link/K7R9");
    await userEvent.click(screen.getByTestId("link-submit"));
    await waitFor(() => expect(screen.getByTestId("link-confirm")).toBeInTheDocument());
    await userEvent.click(screen.getByTestId("link-confirm-approve"));

    await waitFor(() => expect(screen.getByTestId("link-error")).toBeInTheDocument());
  });
});

describe("LinkScreen code changes (R06-13)", () => {
  function Hop() {
    const nav = useNavigate();
    return <button data-testid="hop" onClick={() => nav("/link/NEW2")} />;
  }
  function renderWithHop() {
    return renderWithAuth(
      <>
        <Hop />
        <Routes>
          <Route path="/link/:code?" element={<LinkScreen />} />
        </Routes>
      </>,
      { initialEntries: ["/link/OLD1"] },
    );
  }

  it("prefills the new code when :code changes on the mounted screen, approving nothing", async () => {
    previewDeviceCode.mockResolvedValue({ device: { name: "TV", platform: "tvos" } });
    renderWithHop();
    expect(screen.getByTestId("link-code")).toHaveValue("OLD1");

    await userEvent.click(screen.getByTestId("hop"));

    await waitFor(() => expect(screen.getByTestId("link-code")).toHaveValue("NEW2"));
    expect(previewDeviceCode).not.toHaveBeenCalled();
    expect(approveDeviceCode).not.toHaveBeenCalled();
  });

  it("drops a confirm view for the old code when a different code arrives", async () => {
    previewDeviceCode.mockResolvedValue({ device: { name: "Old TV", platform: "tvos" } });
    renderWithHop();
    await userEvent.click(screen.getByTestId("link-submit"));
    await waitFor(() => expect(screen.getByTestId("link-confirm")).toBeInTheDocument());

    await userEvent.click(screen.getByTestId("hop"));

    await waitFor(() => expect(screen.getByTestId("link-screen")).toBeInTheDocument());
    expect(screen.getByTestId("link-code")).toHaveValue("NEW2");
    expect(approveDeviceCode).not.toHaveBeenCalled();
  });

  it("ignores a preview that settles after the code it was for was replaced", async () => {
    let finishOld!: (v: unknown) => void;
    previewDeviceCode.mockImplementation(
      () =>
        new Promise((resolve) => {
          finishOld = resolve;
        }),
    );
    renderWithHop();
    await userEvent.click(screen.getByTestId("link-submit"));
    await waitFor(() => expect(previewDeviceCode).toHaveBeenCalledWith("OLD1"));
    await userEvent.click(screen.getByTestId("hop"));
    await waitFor(() => expect(screen.getByTestId("link-code")).toHaveValue("NEW2"));

    await act(async () => {
      finishOld({ device: { name: "Old TV", platform: "tvos" } });
    });

    expect(screen.queryByTestId("link-confirm")).not.toBeInTheDocument();
    expect(screen.getByTestId("link-code")).toHaveValue("NEW2");
  });
});
