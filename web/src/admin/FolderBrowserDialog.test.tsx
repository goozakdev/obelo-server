import { describe, it, expect, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "../api/errors";
import type { BrowseDirectoriesOptions, DirectoryListing } from "../api/types";

const { browseDirectories } = vi.hoisted(() => ({
  browseDirectories: vi.fn(),
}));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      browseDirectories: (...a: unknown[]) => browseDirectories(...a),
    },
  };
});

import FolderBrowserDialog from "./FolderBrowserDialog";

const homeListing: DirectoryListing = {
  path: "/home/operator",
  parent: "/home",
  roots: [
    { label: "Home", path: "/home/operator" },
    { label: "/", path: "/" },
  ],
  directories: [
    { name: "Media", path: "/home/operator/Media", readable: true },
    { name: "Restricted", path: "/home/operator/Restricted", readable: false },
  ],
};

const mediaListing: DirectoryListing = {
  path: "/home/operator/Media",
  parent: "/home/operator",
  roots: homeListing.roots,
  directories: [
    { name: "Movies", path: "/home/operator/Media/Movies", readable: true },
  ],
};

const rootListing: DirectoryListing = {
  path: "/",
  roots: homeListing.roots,
  directories: [
    { name: "home", path: "/home", readable: true },
    { name: "media", path: "/media", readable: true },
  ],
};

beforeEach(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.open = true;
  });
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.open = false;
    this.dispatchEvent(new Event("close"));
  });
  browseDirectories.mockReset();
});

describe("FolderBrowserDialog", () => {
  it("opens at default path, renders roots & subdirs, navigates into subdir, up to parent, and jumps to root", async () => {
    const user = userEvent.setup();
    browseDirectories.mockImplementation(async (opts?: BrowseDirectoriesOptions) => {
      if (opts?.path === undefined) return homeListing;
      if (opts.path === "/home/operator/Media") return mediaListing;
      if (opts.path === "/home/operator") return homeListing;
      if (opts.path === "/") return rootListing;
      throw new ApiError(404, "NOT_FOUND", "directory not found");
    });

    render(<FolderBrowserDialog onSelect={() => {}} onClose={() => {}} />);

    // Opens at default path (path omitted).
    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent(
        "/home/operator",
      ),
    );
    expect(browseDirectories).toHaveBeenCalledWith(
      { showHidden: false },
      expect.any(AbortSignal),
    );

    // Home root chip is highlighted as current location.
    expect(screen.getByTestId("folder-browser-root-Home")).toHaveAttribute(
      "aria-current",
      "location",
    );
    expect(screen.getByTestId("folder-browser-root-/")).not.toHaveAttribute(
      "aria-current",
    );

    // Click into Media subdirectory.
    await user.click(screen.getByRole("button", { name: "Media" }));
    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent(
        "/home/operator/Media",
      ),
    );
    expect(screen.getByRole("button", { name: "Movies" })).toBeInTheDocument();

    // Navigate back up via Parent button.
    await user.click(screen.getByTestId("folder-browser-up"));
    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent(
        "/home/operator",
      ),
    );

    // Jump to "/" via root shortcut chip; Up is disabled at "/".
    await user.click(screen.getByTestId("folder-browser-root-/"));
    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent("/"),
    );
    expect(screen.getByTestId("folder-browser-up")).toBeDisabled();
    expect(screen.getByTestId("folder-browser-root-/")).toHaveAttribute(
      "aria-current",
      "location",
    );
  });

  it("opens at initialPath when provided and valid", async () => {
    browseDirectories.mockResolvedValueOnce(mediaListing);

    render(
      <FolderBrowserDialog
        initialPath="  /home/operator/Media  "
        onSelect={() => {}}
        onClose={() => {}}
      />,
    );

    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent(
        "/home/operator/Media",
      ),
    );
    expect(browseDirectories).toHaveBeenCalledTimes(1);
    expect(browseDirectories).toHaveBeenCalledWith(
      { path: "/home/operator/Media", showHidden: false },
      expect.any(AbortSignal),
    );
    expect(screen.queryByTestId("folder-browser-notice")).toBeNull();
  });

  it.each([
    [404, "NOT_FOUND", "directory not found"],
    [403, "FORBIDDEN", "permission denied"],
    [400, "BAD_REQUEST", "path must be an absolute path"],
  ])(
    "falls back to default folder with an inline notice when initialPath returns %i",
    async (status, code, message) => {
      browseDirectories
        .mockRejectedValueOnce(new ApiError(status, code, message))
        .mockResolvedValueOnce(homeListing);

      render(
        <FolderBrowserDialog
          initialPath="/bad/path"
          onSelect={() => {}}
          onClose={() => {}}
        />,
      );

      await waitFor(() =>
        expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent(
          "/home/operator",
        ),
      );
      expect(browseDirectories).toHaveBeenNthCalledWith(
        1,
        { path: "/bad/path", showHidden: false },
        expect.any(AbortSignal),
      );
      expect(browseDirectories).toHaveBeenNthCalledWith(
        2,
        { showHidden: false },
        expect.any(AbortSignal),
      );
      const notice = screen.getByTestId("folder-browser-notice");
      expect(notice).toHaveTextContent("/bad/path");
      expect(notice).toHaveTextContent(/home folder/i);
    },
  );

  it("toggles Show hidden folders and re-queries current directory with showHidden", async () => {
    const user = userEvent.setup();
    const withHidden: DirectoryListing = {
      ...homeListing,
      directories: [
        { name: ".config", path: "/home/operator/.config", readable: true },
        ...homeListing.directories,
      ],
    };

    browseDirectories
      .mockResolvedValueOnce(homeListing)
      .mockResolvedValueOnce(withHidden)
      .mockResolvedValueOnce(homeListing);

    render(<FolderBrowserDialog onSelect={() => {}} onClose={() => {}} />);
    await screen.findByRole("button", { name: "Media" });

    const toggle = screen.getByTestId("folder-browser-show-hidden");
    expect(toggle).not.toBeChecked();

    await user.click(toggle);
    await waitFor(() =>
      expect(screen.getByRole("button", { name: ".config" })).toBeInTheDocument(),
    );
    expect(browseDirectories).toHaveBeenLastCalledWith(
      { path: "/home/operator", showHidden: true },
      expect.any(AbortSignal),
    );

    await user.click(toggle);
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: ".config" })).toBeNull(),
    );
    expect(browseDirectories).toHaveBeenLastCalledWith(
      { path: "/home/operator", showHidden: false },
      expect.any(AbortSignal),
    );
  });

  it("renders unreadable directories as disabled and unclickable", async () => {
    const user = userEvent.setup();
    browseDirectories.mockResolvedValueOnce(homeListing);

    render(<FolderBrowserDialog onSelect={() => {}} onClose={() => {}} />);

    const restricted = await screen.findByRole("button", {
      name: "Restricted (permission denied)",
    });
    expect(restricted).toBeDisabled();
    expect(restricted).toHaveAttribute("title", "Permission denied");

    await user.click(restricted);
    // Only the initial load ran — clicking the disabled directory did not trigger navigation.
    expect(browseDirectories).toHaveBeenCalledTimes(1);
  });

  it("shows empty state when a directory has no subfolders", async () => {
    browseDirectories.mockResolvedValueOnce({
      path: "/media/empty",
      parent: "/media",
      roots: [{ label: "/", path: "/" }],
      directories: [],
    });

    render(<FolderBrowserDialog onSelect={() => {}} onClose={() => {}} />);

    expect(await screen.findByTestId("folder-browser-empty")).toHaveTextContent(
      "No subfolders",
    );
  });

  it("keeps previous roots and listing visible if navigating into a subfolder fails", async () => {
    const user = userEvent.setup();
    browseDirectories
      .mockResolvedValueOnce(homeListing)
      .mockRejectedValueOnce(new ApiError(403, "FORBIDDEN", "permission denied"))
      .mockResolvedValueOnce(rootListing);

    render(<FolderBrowserDialog onSelect={() => {}} onClose={() => {}} />);
    await screen.findByRole("button", { name: "Media" });

    await user.click(screen.getByRole("button", { name: "Media" }));
    expect(await screen.findByTestId("folder-browser-error")).toHaveTextContent(
      "permission denied",
    );
    // Still at /home/operator with roots available so user is not trapped.
    expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent(
      "/home/operator",
    );
    await user.click(screen.getByTestId("folder-browser-root-/"));
    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent("/"),
    );
    expect(screen.queryByTestId("folder-browser-error")).toBeNull();
  });

  it("calls onSelect and onClose when clicking Select this folder", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onClose = vi.fn();
    browseDirectories.mockResolvedValueOnce(mediaListing);

    render(<FolderBrowserDialog onSelect={onSelect} onClose={onClose} />);
    await screen.findByRole("button", { name: "Movies" });

    await user.click(screen.getByTestId("folder-browser-select"));

    expect(onSelect).toHaveBeenCalledWith("/home/operator/Media");
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("does not call onSelect when dismissed via Cancel, close X, backdrop, or ESC", async () => {
    const user = userEvent.setup();
    browseDirectories.mockResolvedValue(homeListing);

    // Cancel button
    const onSelect1 = vi.fn();
    const onClose1 = vi.fn();
    const r1 = render(<FolderBrowserDialog onSelect={onSelect1} onClose={onClose1} />);
    await screen.findByRole("button", { name: "Media" });
    await user.click(screen.getByTestId("folder-browser-cancel"));
    expect(onSelect1).not.toHaveBeenCalled();
    expect(onClose1).toHaveBeenCalledTimes(1);
    r1.unmount();

    // Close X button
    const onSelect2 = vi.fn();
    const onClose2 = vi.fn();
    const r2 = render(<FolderBrowserDialog onSelect={onSelect2} onClose={onClose2} />);
    await screen.findByRole("button", { name: "Media" });
    await user.click(screen.getByTestId("folder-browser-close-x"));
    expect(onSelect2).not.toHaveBeenCalled();
    expect(onClose2).toHaveBeenCalledTimes(1);
    r2.unmount();

    // ESC (cancel event)
    const onSelect3 = vi.fn();
    const onClose3 = vi.fn();
    const r3 = render(<FolderBrowserDialog onSelect={onSelect3} onClose={onClose3} />);
    await screen.findByRole("button", { name: "Media" });
    fireEvent(
      screen.getByTestId("folder-browser-dialog"),
      new Event("cancel", { cancelable: true }),
    );
    expect(onSelect3).not.toHaveBeenCalled();
    expect(onClose3).toHaveBeenCalledTimes(1);
    r3.unmount();

    // Backdrop click
    const onSelect4 = vi.fn();
    const onClose4 = vi.fn();
    render(<FolderBrowserDialog onSelect={onSelect4} onClose={onClose4} />);
    await screen.findByRole("button", { name: "Media" });
    fireEvent.click(screen.getByTestId("folder-browser-dialog"));
    expect(onSelect4).not.toHaveBeenCalled();
    expect(onClose4).toHaveBeenCalledTimes(1);
  });

  it("handles Windows drive roots (parent: '') and virtual drives list (path: '')", async () => {
    const user = userEvent.setup();
    const cDrive: DirectoryListing = {
      path: "C:\\",
      parent: "",
      roots: [
        { label: "C:\\", path: "C:\\" },
        { label: "D:\\", path: "D:\\" },
      ],
      directories: [{ name: "Media", path: "C:\\Media", readable: true }],
    };
    const drivesList: DirectoryListing = {
      path: "",
      roots: cDrive.roots,
      directories: [
        { name: "C:\\", path: "C:\\", readable: true },
        { name: "D:\\", path: "D:\\", readable: true },
      ],
    };
    const dDrive: DirectoryListing = {
      path: "D:\\",
      parent: "",
      roots: cDrive.roots,
      directories: [{ name: "Movies", path: "D:\\Movies", readable: true }],
    };

    browseDirectories.mockImplementation(async (opts?: BrowseDirectoriesOptions) => {
      if (opts?.path === undefined) return cDrive;
      if (opts.path === "") return drivesList;
      if (opts.path === "D:\\") return dDrive;
      throw new ApiError(404, "NOT_FOUND", "not found");
    });

    const onSelect = vi.fn();
    render(<FolderBrowserDialog onSelect={onSelect} onClose={() => {}} />);

    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent("C:\\"),
    );
    // Parent is "" (truthy check would fail here!), so Up MUST be enabled.
    const upBtn = screen.getByTestId("folder-browser-up");
    expect(upBtn).not.toBeDisabled();
    expect(screen.getByTestId("folder-browser-select")).not.toBeDisabled();

    // Navigate up from C:\ to the virtual drives list via path: "".
    await user.click(upBtn);
    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent("Drives"),
    );
    expect(browseDirectories).toHaveBeenLastCalledWith(
      { path: "", showHidden: false },
      expect.any(AbortSignal),
    );
    // At the virtual drives list, Up and Select this folder are disabled.
    expect(screen.getByTestId("folder-browser-up")).toBeDisabled();
    expect(screen.getByTestId("folder-browser-select")).toBeDisabled();

    // Enter D:\ from the drives list, enabling selection again.
    await user.click(
      within(screen.getByTestId("folder-browser-list")).getByRole("button", {
        name: "D:\\",
      }),
    );
    await waitFor(() =>
      expect(screen.getByTestId("folder-browser-current-path")).toHaveTextContent("D:\\"),
    );
    expect(screen.getByTestId("folder-browser-select")).not.toBeDisabled();
    await user.click(screen.getByTestId("folder-browser-select"));
    expect(onSelect).toHaveBeenCalledWith("D:\\");
  });
});
