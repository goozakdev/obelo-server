import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { AuthProvider } from "../auth/session";
import type { ApiClient } from "../api/client";
import { ApiError } from "../api/errors";
import type { DirectoryListing, Library, ScanStatus } from "../api/types";
import { LibrariesProvider } from "../browse/librariesContext";
import { ServerInfoStateProvider } from "../serverInfoContext";
import type { ServerState } from "../useServerInfo";

// SetupScreen — first run (ADR-0013) plus the metadata-services decision
// (ADR-0032) and the Add Libraries onboarding step. The apiClient is the one
// seam; the router and the real AuthProvider are live, so the
// auto-login-then-ask ordering is exercised rather than assumed (the consent
// and library endpoints are Admin-only — calling them before the login lands
// would 403).
//
// The behavior under test is the CONTROL guarantee: on a build that ships default
// TMDB / fanart.tv credentials, the operator is asked before this server can use
// them, is told the keys are not theirs, and is told they can supply their own.

const {
  setup,
  getEnrichmentConsent,
  setEnrichmentConsent,
  login,
  createLibrary,
  scanLibrary,
  browseDirectories,
  listLibraries,
} = vi.hoisted(() => ({
  setup: vi.fn(),
  getEnrichmentConsent: vi.fn(),
  setEnrichmentConsent: vi.fn(),
  login: vi.fn(),
  createLibrary: vi.fn(),
  scanLibrary: vi.fn(),
  browseDirectories: vi.fn(),
  listLibraries: vi.fn(),
}));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      setup: (...a: unknown[]) => setup(...a),
      getEnrichmentConsent: (...a: unknown[]) => getEnrichmentConsent(...a),
      setEnrichmentConsent: (...a: unknown[]) => setEnrichmentConsent(...a),
      createLibrary: (...a: unknown[]) => createLibrary(...a),
      scanLibrary: (...a: unknown[]) => scanLibrary(...a),
      browseDirectories: (...a: unknown[]) => browseDirectories(...a),
      listLibraries: (...a: unknown[]) => listLibraries(...a),
    },
  };
});

import SetupScreen from "./SetupScreen";

// The AuthProvider's client seam: enough for the provider to mount unauthenticated
// and to complete the auto-login SetupScreen performs after creating the admin.
function authStubClient(): ApiClient {
  return {
    token: null,
    setToken: () => {},
    setTokenDurable: () => {},
    setUnauthorizedHandler: () => {},
    verifySession: () => Promise.resolve({}),
    serverInfo: () =>
      Promise.resolve({ version: "test", supportedVersions: [1], features: {}, setupRequired: false }),
    login: (...a: unknown[]) => login(...a),
  } as unknown as ApiClient;
}

function makeLib(over: Partial<Library> = {}): Library {
  return {
    id: "lib-1",
    name: "Movies",
    kind: "movie",
    rootFolders: [{ id: "r1", path: "/media/movies" }],
    ...over,
  };
}

function makeScanStatus(over: Partial<ScanStatus> = {}): ScanStatus {
  return {
    libraryId: "lib-1",
    state: "running",
    titleCount: 0,
    titlesFound: 0,
    filesFound: 0,
    ...over,
  };
}

const sampleListing: DirectoryListing = {
  path: "/media",
  parent: "/",
  roots: [
    { label: "Home", path: "/home/operator" },
    { label: "/", path: "/" },
  ],
  directories: [
    { name: "movies", path: "/media/movies", readable: true },
    { name: "tv", path: "/media/tv", readable: true },
  ],
};

function renderSetup(
  refresh: () => void = () => {},
  state: ServerState = { status: "loading" },
  { withLibrariesProvider = false }: { withLibrariesProvider?: boolean } = {},
) {
  function Wrapper({ children }: { children: ReactNode }) {
    const inner = withLibrariesProvider ? (
      <LibrariesProvider>{children}</LibrariesProvider>
    ) : (
      children
    );
    return (
      <MemoryRouter initialEntries={["/setup"]}>
        <ServerInfoStateProvider state={state} refresh={refresh}>
          <AuthProvider client={authStubClient()}>{inner}</AuthProvider>
        </ServerInfoStateProvider>
      </MemoryRouter>
    );
  }
  return render(
    <Routes>
      <Route path="/setup" element={<SetupScreen />} />
      <Route path="/" element={<div data-testid="home" />} />
    </Routes>,
    { wrapper: Wrapper },
  );
}

// Fill in step 1 and submit it — the precondition for every metadata-step case.
async function createAdmin(user: ReturnType<typeof userEvent.setup>) {
  const token = screen.queryByTestId("setup-claim-token");
  if (token) await user.type(token, "CLAIM-123");
  await user.type(screen.getByTestId("setup-username"), "operator");
  await user.type(screen.getByTestId("setup-password"), "hunter2hunter2");
  await user.click(screen.getByTestId("setup-submit"));
}

// Complete steps 1 and 2 (pre-seeded consent skips step 2) to land on step 3.
async function reachLibrariesStep(user: ReturnType<typeof userEvent.setup>) {
  getEnrichmentConsent.mockResolvedValue({ state: "granted", credentialSource: "operator" });
  await createAdmin(user);
  await waitFor(() =>
    expect(screen.getByTestId("setup-libraries-step")).toBeInTheDocument(),
  );
}

beforeEach(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.open = true;
  });
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.open = false;
    this.dispatchEvent(new Event("close"));
  });

  window.localStorage.clear();
  setup.mockReset().mockResolvedValue({ user: { id: "u1", username: "operator", role: "admin" } });
  login.mockReset().mockResolvedValue({
    token: "t1",
    user: { id: "u1", username: "operator", role: "admin" },
  });
  getEnrichmentConsent.mockReset().mockResolvedValue({ state: "unset", credentialSource: "bootstrap" });
  setEnrichmentConsent.mockReset().mockResolvedValue({ state: "granted" });
  createLibrary.mockReset().mockResolvedValue(makeLib());
  scanLibrary.mockReset().mockResolvedValue(makeScanStatus());
  browseDirectories.mockReset().mockResolvedValue(sampleListing);
  listLibraries.mockReset().mockResolvedValue([]);
});

function readyState(setupClaimRequired?: boolean): ServerState {
  return {
    status: "ready",
    info: {
      id: "srv1",
      name: "Test",
      version: "test",
      supportedVersions: [1],
      features: {},
      setupRequired: true,
      setupClaimRequired,
    },
  };
}

describe("SetupScreen claim token (ADR-0072)", () => {
  it("asks for the claim token and sends it when the server requires it", async () => {
    const user = userEvent.setup();
    renderSetup(() => {}, readyState(true));
    expect(screen.getByTestId("setup-claim-token")).toBeInTheDocument();
    await createAdmin(user);
    await waitFor(() =>
      expect(setup).toHaveBeenCalledWith({ claimToken: "CLAIM-123", username: "operator", password: "hunter2hunter2" }),
    );
  });

  it("still asks for it while the handshake is unread or from an older server", () => {
    renderSetup();
    expect(screen.getByTestId("setup-claim-token")).toBeInTheDocument();
  });

  it("hides the token field and omits it when the server waives it", async () => {
    const user = userEvent.setup();
    renderSetup(() => {}, readyState(false));
    expect(screen.queryByTestId("setup-claim-token")).not.toBeInTheDocument();
    expect(screen.queryByText(/claim token/i)).not.toBeInTheDocument();
    await createAdmin(user);
    await waitFor(() => expect(setup).toHaveBeenCalledWith({ username: "operator", password: "hunter2hunter2" }));
  });
});

describe("SetupScreen first-run metadata decision", () => {
  it("asks about metadata services after creating the admin, before anything is enabled", async () => {
    const user = userEvent.setup();
    renderSetup();

    await createAdmin(user);

    // The wizard does not end at "admin created": it asks the question first.
    await waitFor(() => expect(screen.getByTestId("setup-metadata-step")).toBeInTheDocument());
    expect(screen.queryByTestId("home")).not.toBeInTheDocument();
    // And it has asked NOTHING of the metadata providers yet — the decision is
    // recorded only when the operator answers.
    expect(setEnrichmentConsent).not.toHaveBeenCalled();

    // The consent read happens after the login, or it would 403 on the Admin-only
    // endpoint. Ordering is the contract here, so assert it directly.
    expect(login).toHaveBeenCalled();
    expect(login.mock.invocationCallOrder[0]).toBeLessThan(
      getEnrichmentConsent.mock.invocationCallOrder[0],
    );
  });

  it("tells an official-build operator the bundled keys are not theirs, and where to use their own", async () => {
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);

    const note = await screen.findByTestId("setup-metadata-credentials");
    expect(note).toHaveAttribute("data-source", "bootstrap");
    // The two facts an operator of a pre-compiled binary / Docker image cannot
    // otherwise know: the credentials came with the build and are shared, and
    // their own keys are accepted instead.
    expect(note.textContent).toMatch(/bundled|comes with/i);
    expect(note.textContent).toMatch(/your own/i);
    expect(note.textContent).toMatch(/Metadata Providers/i);
  });

  it("says the opposite on a build that ships no keys", async () => {
    getEnrichmentConsent.mockResolvedValue({ state: "unset", credentialSource: "none" });
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);

    const note = await screen.findByTestId("setup-metadata-credentials");
    expect(note).toHaveAttribute("data-source", "none");
    expect(note.textContent).toMatch(/no metadata API keys/i);
  });

  it("records a grant and advances to the libraries step before landing on Home", async () => {
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);

    await user.click(await screen.findByTestId("setup-metadata-enable"));

    await waitFor(() => expect(setEnrichmentConsent).toHaveBeenCalledWith(true));
    await waitFor(() => expect(screen.getByTestId("setup-libraries-step")).toBeInTheDocument());
    expect(screen.queryByTestId("home")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("setup-libraries-done"));
    await waitFor(() => expect(screen.getByTestId("home")).toBeInTheDocument());
  });

  it("records a decline and advances to the libraries step before landing on Home", async () => {
    setEnrichmentConsent.mockResolvedValue({ state: "declined" });
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);

    await user.click(await screen.findByTestId("setup-metadata-decline"));

    // Declining is a RECORDED decision, not a skip: the server must be told, so
    // the catch-up gate does not re-ask a question already answered.
    await waitFor(() => expect(setEnrichmentConsent).toHaveBeenCalledWith(false));
    await waitFor(() => expect(screen.getByTestId("setup-libraries-step")).toBeInTheDocument());
    expect(screen.queryByTestId("home")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("setup-libraries-done"));
    await waitFor(() => expect(screen.getByTestId("home")).toBeInTheDocument());
  });

  it("does not re-ask when the decision was pre-seeded as granted, advancing straight to libraries", async () => {
    getEnrichmentConsent.mockResolvedValue({ state: "granted", credentialSource: "operator" });
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);

    await waitFor(() => expect(screen.getByTestId("setup-libraries-step")).toBeInTheDocument());
    expect(screen.queryByTestId("setup-metadata-step")).not.toBeInTheDocument();
    expect(screen.queryByTestId("home")).not.toBeInTheDocument();
    expect(setEnrichmentConsent).not.toHaveBeenCalled();

    await user.click(screen.getByTestId("setup-libraries-done"));
    await waitFor(() => expect(screen.getByTestId("home")).toBeInTheDocument());
  });

  it("does not re-ask when the decision was pre-seeded as declined, advancing straight to libraries", async () => {
    getEnrichmentConsent.mockResolvedValue({ state: "declined", credentialSource: "bootstrap" });
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);

    await waitFor(() => expect(screen.getByTestId("setup-libraries-step")).toBeInTheDocument());
    expect(screen.queryByTestId("setup-metadata-step")).not.toBeInTheDocument();
    expect(setEnrichmentConsent).not.toHaveBeenCalled();
  });

  it("never traps the operator in setup when the consent read fails", async () => {
    getEnrichmentConsent.mockRejectedValue(new Error("boom"));
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);

    // The admin exists; a failure on a secondary concern skips the metadata step
    // and moves on to libraries. Enrichment stays off — the server gate, not this
    // screen, is what holds that line.
    await waitFor(() => expect(screen.getByTestId("setup-libraries-step")).toBeInTheDocument());
    expect(setEnrichmentConsent).not.toHaveBeenCalled();

    await user.click(screen.getByTestId("setup-libraries-done"));
    await waitFor(() => expect(screen.getByTestId("home")).toBeInTheDocument());
  });

  it("offers a way past a failed save, advancing to the libraries step", async () => {
    setEnrichmentConsent.mockRejectedValue(new Error("boom"));
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);

    await user.click(await screen.findByTestId("setup-metadata-enable"));
    expect(await screen.findByTestId("setup-error")).toBeInTheDocument();

    await user.click(screen.getByTestId("setup-metadata-skip"));
    await waitFor(() => expect(screen.getByTestId("setup-libraries-step")).toBeInTheDocument());
    expect(screen.queryByTestId("setup-error")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("setup-libraries-done"));
    await waitFor(() => expect(screen.getByTestId("home")).toBeInTheDocument());
  });

  it("keeps the admin creation failure on step 1", async () => {
    setup.mockRejectedValue(new Error("bad claim token"));
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);

    expect(await screen.findByTestId("setup-error")).toBeInTheDocument();
    expect(screen.queryByTestId("setup-metadata-step")).not.toBeInTheDocument();
    expect(screen.queryByTestId("setup-libraries-step")).not.toBeInTheDocument();
    expect(getEnrichmentConsent).not.toHaveBeenCalled();
  });

  it("retries only the login when the admin was created but the login failed", async () => {
    login.mockRejectedValueOnce(new Error("network blip"));
    const user = userEvent.setup();
    renderSetup();
    await createAdmin(user);
    expect(await screen.findByTestId("setup-error")).toBeInTheDocument();
    expect(setup).toHaveBeenCalledTimes(1);

    await user.click(screen.getByTestId("setup-submit"));
    await waitFor(() => expect(screen.getByTestId("setup-metadata-step")).toBeInTheDocument());
    // The server already has its admin: setup is not asked to create another.
    expect(setup).toHaveBeenCalledTimes(1);
    expect(login).toHaveBeenCalledTimes(2);
  });

  it("re-reads the server handshake and libraries list only when setup finishes, so SetupGate never unmounts mid-wizard", async () => {
    const refresh = vi.fn();
    const user = userEvent.setup();
    renderSetup(refresh, { status: "loading" }, { withLibrariesProvider: true });
    await reachLibrariesStep(user);

    // Mid-wizard (on Step 3): refreshServerInfo must NOT have run yet or
    // SetupGate would unmount SetupScreen before the operator finishes.
    expect(refresh).not.toHaveBeenCalled();
    const callsBeforeDone = listLibraries.mock.calls.length;

    await user.click(screen.getByTestId("setup-libraries-done"));
    await waitFor(() => expect(screen.getByTestId("home")).toBeInTheDocument());
    expect(refresh).toHaveBeenCalledTimes(1);
    await waitFor(() =>
      expect(listLibraries.mock.calls.length).toBeGreaterThan(callsBeforeDone),
    );
  });
});

describe("SetupScreen first-run libraries step", () => {
  it("allows finishing immediately with 0 libraries", async () => {
    const refresh = vi.fn();
    const user = userEvent.setup();
    renderSetup(refresh);
    await reachLibrariesStep(user);

    expect(screen.queryByTestId("setup-added-libraries")).not.toBeInTheDocument();
    const doneButton = screen.getByTestId("setup-libraries-done");
    expect(doneButton).toBeEnabled();
    expect(doneButton).toHaveClass("nav-link");

    await user.click(doneButton);
    await waitFor(() => expect(screen.getByTestId("home")).toBeInTheDocument());
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(createLibrary).not.toHaveBeenCalled();
  });

  it("adds a library via kind picker and Browse folder dialog, starts a scan, shows it in the added list, and resets the form", async () => {
    const user = userEvent.setup();
    browseDirectories
      .mockResolvedValueOnce(sampleListing)
      .mockResolvedValueOnce({
        path: "/media/movies",
        parent: "/media",
        roots: sampleListing.roots,
        directories: [],
      });
    createLibrary.mockResolvedValueOnce(
      makeLib({
        id: "lib-movies",
        name: "Movies",
        kind: "movie",
        rootFolders: [{ id: "r1", path: "/media/movies" }],
      }),
    );

    renderSetup();
    await reachLibrariesStep(user);

    await user.click(screen.getByTestId("add-library-kind-movie"));
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("Movies");

    // Browse for a folder via FolderBrowserDialog.
    await user.click(screen.getByTestId("add-library-browse-folder"));
    const movieEntry = await screen.findByRole("button", { name: "movies" });
    await user.click(movieEntry);
    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent(
        "/media/movies",
      ),
    );
    await user.click(screen.getByTestId("folder-browser-select"));

    expect(screen.getByTestId("add-library-path-input")).toHaveValue("/media/movies");

    await user.click(screen.getByTestId("add-library-submit"));

    await waitFor(() =>
      expect(createLibrary).toHaveBeenCalledWith({
        name: "Movies",
        kind: "movie",
        rootFolders: ["/media/movies"],
      }),
    );
    expect(scanLibrary).toHaveBeenCalledWith("lib-movies");

    // Library appears in the added list and the form resets back to the kind picker.
    const addedList = await screen.findByTestId("setup-added-libraries");
    const items = screen.getAllByTestId("setup-added-library");
    expect(items).toHaveLength(1);
    expect(addedList).toHaveTextContent("Movies");
    expect(addedList).toHaveTextContent("/media/movies");
    expect(screen.queryByTestId("add-library-details")).not.toBeInTheDocument();

    // Done button becomes primary once at least one library has been added.
    const doneButton = screen.getByTestId("setup-libraries-done");
    expect(doneButton).toHaveClass("auth-submit");
    await user.click(doneButton);
    await waitFor(() => expect(screen.getByTestId("home")).toBeInTheDocument());
  });

  it("adds multiple libraries in sequence with collision-avoiding auto-numbering", async () => {
    const user = userEvent.setup();
    createLibrary
      .mockResolvedValueOnce(
        makeLib({
          id: "lib-tv-1",
          name: "TV",
          kind: "tv",
          rootFolders: [{ id: "r1", path: "/media/tv" }],
        }),
      )
      .mockResolvedValueOnce(
        makeLib({
          id: "lib-tv-2",
          name: "TV 2",
          kind: "tv",
          rootFolders: [{ id: "r2", path: "/media/tv-kids" }],
        }),
      );

    renderSetup();
    await reachLibrariesStep(user);

    // First TV library → auto-fills "TV".
    await user.click(screen.getByTestId("add-library-kind-tv"));
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("TV");
    await user.type(screen.getByTestId("add-library-path-input"), "/media/tv");
    await user.click(screen.getByTestId("add-library-submit"));

    await waitFor(() => expect(screen.getAllByTestId("setup-added-library")).toHaveLength(1));
    expect(screen.queryByTestId("add-library-details")).not.toBeInTheDocument();

    // Second TV library → auto-fills "TV 2" using existingNames from addedLibraries.
    await user.click(screen.getByTestId("add-library-kind-tv"));
    expect(screen.getByTestId("add-library-name-input")).toHaveValue("TV 2");
    await user.type(screen.getByTestId("add-library-path-input"), "/media/tv-kids");
    await user.click(screen.getByTestId("add-library-submit"));

    await waitFor(() => expect(screen.getAllByTestId("setup-added-library")).toHaveLength(2));
    expect(createLibrary).toHaveBeenNthCalledWith(2, {
      name: "TV 2",
      kind: "tv",
      rootFolders: ["/media/tv-kids"],
    });
    expect(scanLibrary).toHaveBeenNthCalledWith(1, "lib-tv-1");
    expect(scanLibrary).toHaveBeenNthCalledWith(2, "lib-tv-2");

    const items = screen.getAllByTestId("setup-added-library");
    expect(items[0]).toHaveTextContent("TV");
    expect(items[0]).toHaveTextContent("/media/tv");
    expect(items[1]).toHaveTextContent("TV 2");
    expect(items[1]).toHaveTextContent("/media/tv-kids");

    await user.click(screen.getByTestId("setup-libraries-done"));
    await waitFor(() => expect(screen.getByTestId("home")).toBeInTheDocument());
  });

  it("renders 409 FOLDER_OVERLAP inline without leaving the libraries step", async () => {
    const user = userEvent.setup();
    createLibrary.mockRejectedValueOnce(
      new ApiError(409, "FOLDER_OVERLAP", "Folder overlaps an existing library."),
    );

    renderSetup();
    await reachLibrariesStep(user);

    await user.click(screen.getByTestId("add-library-kind-music"));
    await user.type(screen.getByTestId("add-library-path-input"), "/media/music");
    await user.click(screen.getByTestId("add-library-submit"));

    const err = await screen.findByTestId("add-library-error");
    expect(err).toHaveAttribute("data-overlap", "true");
    expect(err).toHaveTextContent("Folder overlaps an existing library.");
    expect(screen.getByTestId("setup-libraries-step")).toBeInTheDocument();
    expect(screen.queryByTestId("home")).not.toBeInTheDocument();
    expect(screen.queryByTestId("setup-added-libraries")).not.toBeInTheDocument();
  });
});

describe("SetupScreen username rule", () => {
  it("states the username rule beside the username field", () => {
    renderSetup();
    const rule = screen.getByTestId("setup-username-rule");
    expect(rule).toHaveTextContent("1 to 64 characters");
    expect(rule).toHaveTextContent("invisible characters");
    expect(rule).toHaveTextContent(/case/i);
  });
});
