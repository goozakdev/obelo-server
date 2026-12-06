import { useEffect, useRef, useState } from "react";
import { apiClient } from "../api/client";
import { useMusicFavoritesRefresh } from "./MusicLayoutContext";

// The heart toggle for an Album or Track (PUT / DELETE /favorites/{id}). Outline =
// not favorited, filled = favorited. A click flips it at once and rolls back if the
// request fails (reported through onError); a click while a request is still in
// flight is ignored so the final state always matches the last one sent. The
// persistent rail's Favorites tab is told to refetch when a toggle lands.

export default function FavoriteHeart({
  itemId,
  initial,
  testId,
  onError,
}: {
  /** The Album id or the Track's Title id. */
  itemId: string;
  /** Favorite state as the server last reported it. */
  initial: boolean;
  testId: string;
  onError?: () => void;
}) {
  const [favorited, setFavorited] = useState(initial);
  const pending = useRef(false);
  const refreshFavorites = useMusicFavoritesRefresh();

  // A server value that arrived while a request was pending; adopted if that request fails.
  const arrived = useRef<{ value: boolean } | null>(null);

  // A reload of the screen reports fresh server state. While a toggle is pending the
  // optimistic state wins (the refetch after the request settles brings the truth).
  useEffect(() => {
    if (pending.current) {
      arrived.current = { value: initial };
      return;
    }
    setFavorited(initial);
  }, [initial]);

  const toggle = () => {
    if (pending.current) return;
    pending.current = true;
    arrived.current = null;
    const next = !favorited;
    setFavorited(next);
    (next ? apiClient.addFavorite(itemId) : apiClient.removeFavorite(itemId))
      .then(refreshFavorites)
      .catch(() => {
        setFavorited(arrived.current ? arrived.current.value : !next);
        onError?.();
      })
      .finally(() => {
        pending.current = false;
      });
  };

  return (
    <button
      type="button"
      className={`favorite-heart${favorited ? " is-favorited" : ""}`}
      data-testid={testId}
      aria-pressed={favorited}
      aria-label={favorited ? "Remove from favorites" : "Add to favorites"}
      onClick={toggle}
    >
      <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true" focusable="false">
        <path
          d="M12 21s-7.5-4.6-9.6-9.2C.9 8.4 2.7 4.8 6.2 4.8c2.1 0 3.9 1.2 5.8 3.3 1.9-2.1 3.7-3.3 5.8-3.3 3.5 0 5.3 3.6 3.8 7C19.5 16.4 12 21 12 21z"
          fill={favorited ? "currentColor" : "none"}
          stroke="currentColor"
          strokeWidth="2"
          strokeLinejoin="round"
        />
      </svg>
    </button>
  );
}
