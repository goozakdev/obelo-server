import AppHeader from "../browse/AppHeader";
import { useOptionalServerState } from "../serverInfoContext";
import tmdbLogo from "../assets/attribution/tmdb.svg";
import musicBrainzLogo from "../assets/attribution/musicbrainz.svg";
import fanartTvLogo from "../assets/attribution/fanarttv.png";
import theAudioDbLogo from "../assets/attribution/theaudiodb.png";

// In-app About & Credits screen, reachable by every signed-in role (Members and
// Admins alike) from the user menu in AppHeader. Metadata providers require
// attribution visible inside the application — not only in a repository README —
// and every logo here is bundled into the SPA so viewing this screen makes zero
// outbound requests to third-party hosts (ADR-0001).

export default function AboutScreen() {
  const serverState = useOptionalServerState();
  const serverInfo = serverState?.status === "ready" ? serverState.info : null;

  return (
    <div className="app-shell" data-testid="about-screen">
      <AppHeader />
      <main className="app-main">
        <h1 className="app-title about-page-title">About Obelo</h1>

        {serverInfo && (
          <section className="card about-card" data-testid="about-server-info">
            <h2 className="card-title">Server</h2>
            <dl className="meta">
              <div className="meta-row">
                <dt>Name</dt>
                <dd data-testid="about-server-name">{serverInfo.name}</dd>
              </div>
              <div className="meta-row">
                <dt>Version</dt>
                <dd data-testid="about-server-version">{serverInfo.version}</dd>
              </div>
            </dl>
          </section>
        )}

        <section className="card about-card" data-testid="about-attribution">
          <h2 className="card-title">Metadata &amp; Content Attribution</h2>
          <p className="about-intro">
            Obelo&rsquo;s metadata, subtitle, and lyrics enrichment is optional
            and, when enabled, decorates your library using the public sources
            below. Obelo is not endorsed by or affiliated with any of them.
          </p>

          <ul className="attribution-list" data-testid="attribution-list">
            <li className="attribution-row" data-testid="attribution-tmdb">
              <div className="attribution-mark">
                <img
                  src={tmdbLogo}
                  alt="TMDB"
                  className="attribution-logo attribution-logo-tmdb"
                />
              </div>
              <div className="attribution-body">
                <p>
                  Movie &amp; TV metadata and artwork.{" "}
                  <strong>
                    This product uses the TMDB API but is not endorsed or
                    certified by{" "}
                    <a
                      href="https://www.themoviedb.org/"
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      TMDB
                    </a>
                    .
                  </strong>
                </p>
              </div>
            </li>

            <li className="attribution-row" data-testid="attribution-thetvdb">
              <div className="attribution-mark">
                <span className="attribution-name">TheTVDB</span>
              </div>
              <div className="attribution-body">
                <p>
                  TV show, season, and episode metadata. Metadata provided by{" "}
                  <a
                    href="https://thetvdb.com/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    TheTVDB
                  </a>
                  . Please consider adding missing information or subscribing.
                </p>
              </div>
            </li>

            <li className="attribution-row" data-testid="attribution-omdb">
              <div className="attribution-mark">
                <span className="attribution-name">OMDb API</span>
              </div>
              <div className="attribution-body">
                <p>
                  Supplemental movie plots, content ratings, and genres from the{" "}
                  <a
                    href="https://www.omdbapi.com/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    OMDb API
                  </a>
                  , licensed under{" "}
                  <a
                    href="https://creativecommons.org/licenses/by-nc/4.0/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    CC BY-NC 4.0
                  </a>
                  .
                </p>
              </div>
            </li>

            <li className="attribution-row" data-testid="attribution-anidb">
              <div className="attribution-mark">
                <span className="attribution-name">AniDB</span>
              </div>
              <div className="attribution-body">
                <p>
                  Anime metadata and cover artwork from{" "}
                  <a
                    href="https://anidb.net/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    AniDB
                  </a>
                  .
                </p>
              </div>
            </li>

            <li className="attribution-row" data-testid="attribution-musicbrainz">
              <div className="attribution-mark">
                <img
                  src={musicBrainzLogo}
                  alt="MusicBrainz"
                  className="attribution-logo attribution-logo-tall"
                />
              </div>
              <div className="attribution-body">
                <p>
                  Music metadata (artists, albums, tracks, and community genre
                  tags) from{" "}
                  <a
                    href="https://musicbrainz.org/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    MusicBrainz
                  </a>
                  , the open music encyclopedia. Core data is CC0; community
                  tags are licensed under{" "}
                  <a
                    href="https://creativecommons.org/licenses/by-nc-sa/3.0/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    CC BY-NC-SA 3.0
                  </a>
                  .
                </p>
              </div>
            </li>

            <li
              className="attribution-row"
              data-testid="attribution-coverartarchive"
            >
              <div className="attribution-mark">
                <span className="attribution-name">Cover Art Archive</span>
              </div>
              <div className="attribution-body">
                <p>
                  Album cover artwork sourced from the{" "}
                  <a
                    href="https://coverartarchive.org/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    Cover Art Archive
                  </a>
                  . Images remain the copyright of their respective owners.
                </p>
              </div>
            </li>

            <li className="attribution-row" data-testid="attribution-fanarttv">
              <div className="attribution-mark">
                <img
                  src={fanartTvLogo}
                  alt="fanart.tv"
                  className="attribution-logo attribution-logo-tall"
                />
              </div>
              <div className="attribution-body">
                <p>
                  Additional artist, movie, and TV artwork courtesy of{" "}
                  <a
                    href="https://fanart.tv/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    fanart.tv
                  </a>
                  .
                </p>
              </div>
            </li>

            <li
              className="attribution-row"
              data-testid="attribution-theaudiodb"
            >
              <div className="attribution-mark">
                <img
                  src={theAudioDbLogo}
                  alt="TheAudioDB"
                  className="attribution-logo"
                />
              </div>
              <div className="attribution-body">
                <p>
                  Artist images and biographies courtesy of{" "}
                  <a
                    href="https://www.theaudiodb.com/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    TheAudioDB
                  </a>
                  .
                </p>
              </div>
            </li>

            <li
              className="attribution-row"
              data-testid="attribution-opensubtitles"
            >
              <div className="attribution-mark">
                <span className="attribution-name">OpenSubtitles</span>
              </div>
              <div className="attribution-body">
                <p>
                  Optional video subtitles sourced from{" "}
                  <a
                    href="https://www.opensubtitles.com/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    OpenSubtitles
                  </a>
                  .
                </p>
              </div>
            </li>

            <li className="attribution-row" data-testid="attribution-lrclib">
              <div className="attribution-mark">
                <span className="attribution-name">LRCLIB</span>
              </div>
              <div className="attribution-body">
                <p>
                  Optional synced and plain song lyrics sourced from{" "}
                  <a
                    href="https://lrclib.net/"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    LRCLIB
                  </a>
                  .
                </p>
              </div>
            </li>
          </ul>

          <p className="about-footnote">
            Logos and trademarks are the property of their respective owners and
            are used here solely to credit the data sources.
          </p>
        </section>
      </main>
    </div>
  );
}
