import { describe, it, expect, beforeEach, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import { renderWithAuth } from "../test/renderWithAuth";
import AboutScreen from "./AboutScreen";
import tmdbSvgRaw from "../assets/attribution/tmdb.svg?raw";
import musicBrainzSvgRaw from "../assets/attribution/musicbrainz.svg?raw";

beforeEach(() => {
  window.localStorage.clear();
  vi.restoreAllMocks();
});

describe("AboutScreen", () => {
  it("renders server identity from the handshake", () => {
    renderWithAuth(<AboutScreen />, { initialEntries: ["/about"] });

    expect(screen.getByTestId("about-screen")).toBeInTheDocument();
    expect(screen.getByTestId("about-server-name")).toHaveTextContent(
      "Test Server",
    );
    expect(screen.getByTestId("about-server-version")).toHaveTextContent("test");
  });

  it("renders TMDB logo and exact non-endorsement notice", () => {
    renderWithAuth(<AboutScreen />, { initialEntries: ["/about"] });

    const row = screen.getByTestId("attribution-tmdb");
    const logo = within(row).getByRole("img", { name: "TMDB" });
    expect(logo).toHaveAttribute("src");
    expect(row).toHaveTextContent(
      "This product uses the TMDB API but is not endorsed or certified by TMDB.",
    );
    const link = within(row).getByRole("link", { name: "TMDB" });
    expect(link).toHaveAttribute("href", "https://www.themoviedb.org/");
  });

  it("renders TheTVDB attribution text and direct link", () => {
    renderWithAuth(<AboutScreen />, { initialEntries: ["/about"] });

    const row = screen.getByTestId("attribution-thetvdb");
    expect(row).toHaveTextContent(
      "Metadata provided by TheTVDB. Please consider adding missing information or subscribing.",
    );
    expect(within(row).getByRole("link", { name: "TheTVDB" })).toHaveAttribute(
      "href",
      "https://thetvdb.com/",
    );
  });

  it("renders OMDb attribution with CC BY-NC 4.0 license link", () => {
    renderWithAuth(<AboutScreen />, { initialEntries: ["/about"] });

    const row = screen.getByTestId("attribution-omdb");
    expect(within(row).getByRole("link", { name: "OMDb API" })).toHaveAttribute(
      "href",
      "https://www.omdbapi.com/",
    );
    expect(
      within(row).getByRole("link", { name: "CC BY-NC 4.0" }),
    ).toHaveAttribute("href", "https://creativecommons.org/licenses/by-nc/4.0/");
  });

  it("renders MusicBrainz attribution with CC BY-NC-SA 3.0 notice and Cover Art Archive credit", () => {
    renderWithAuth(<AboutScreen />, { initialEntries: ["/about"] });

    const mb = screen.getByTestId("attribution-musicbrainz");
    expect(within(mb).getByRole("img", { name: "MusicBrainz" })).toBeInTheDocument();
    expect(within(mb).getByRole("link", { name: "MusicBrainz" })).toHaveAttribute(
      "href",
      "https://musicbrainz.org/",
    );
    expect(
      within(mb).getByRole("link", { name: "CC BY-NC-SA 3.0" }),
    ).toHaveAttribute(
      "href",
      "https://creativecommons.org/licenses/by-nc-sa/3.0/",
    );

    const caa = screen.getByTestId("attribution-coverartarchive");
    expect(
      within(caa).getByRole("link", { name: "Cover Art Archive" }),
    ).toHaveAttribute("href", "https://coverartarchive.org/");
  });

  it("renders AniDB, fanart.tv, TheAudioDB, OpenSubtitles, and LRCLIB credits", () => {
    renderWithAuth(<AboutScreen />, { initialEntries: ["/about"] });

    expect(
      within(screen.getByTestId("attribution-anidb")).getByRole("link", {
        name: "AniDB",
      }),
    ).toHaveAttribute("href", "https://anidb.net/");

    const fanart = screen.getByTestId("attribution-fanarttv");
    expect(within(fanart).getByRole("img", { name: "fanart.tv" })).toBeInTheDocument();
    expect(within(fanart).getByRole("link", { name: "fanart.tv" })).toHaveAttribute(
      "href",
      "https://fanart.tv/",
    );

    const audioDb = screen.getByTestId("attribution-theaudiodb");
    expect(
      within(audioDb).getByRole("img", { name: "TheAudioDB" }),
    ).toBeInTheDocument();
    expect(
      within(audioDb).getByRole("link", { name: "TheAudioDB" }),
    ).toHaveAttribute("href", "https://www.theaudiodb.com/");

    expect(
      within(screen.getByTestId("attribution-opensubtitles")).getByRole("link", {
        name: "OpenSubtitles",
      }),
    ).toHaveAttribute("href", "https://www.opensubtitles.com/");

    expect(
      within(screen.getByTestId("attribution-lrclib")).getByRole("link", {
        name: "LRCLIB",
      }),
    ).toHaveAttribute("href", "https://lrclib.net/");
  });

  it("opens all external attribution links safely in a new tab and is accessible to Members", () => {
    renderWithAuth(<AboutScreen />, {
      initialEntries: ["/about"],
      user: { id: "u2", username: "viewer", role: "member" },
    });

    const list = screen.getByTestId("attribution-list");
    const links = within(list).getAllByRole("link");
    expect(links.length).toBeGreaterThanOrEqual(12);
    for (const link of links) {
      expect(link).toHaveAttribute("target", "_blank");
      expect(link).toHaveAttribute("rel", "noopener noreferrer");
    }
  });

  it("keeps bundled attribution SVGs free of inline styles so CSP style-src 'self' never strips fills", () => {
    for (const svg of [tmdbSvgRaw, musicBrainzSvgRaw]) {
      expect(svg).not.toMatch(/<style[\s>]/i);
      expect(svg).not.toMatch(/\sstyle=/i);
    }
  });
});
