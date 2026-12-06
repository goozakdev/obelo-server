-- Per-User Favorites: a mark on a music Album or Track. An Album is not a Title,
-- so the mark points at albums(id) or titles(id) through whichever of the two
-- columns its kind names; the other stays NULL. Either parent's deletion (an
-- Album's cascade also drops its Tracks) and the User's deletion remove the mark.
-- id is monotonic so "newest first" is stable within one created_at second.
CREATE TABLE favorites (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    TEXT NOT NULL REFERENCES users(id)  ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('album', 'track')),
    album_id   TEXT REFERENCES albums(id) ON DELETE CASCADE,
    title_id   TEXT REFERENCES titles(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    CHECK ((kind = 'album' AND album_id IS NOT NULL AND title_id IS NULL)
        OR (kind = 'track' AND title_id IS NOT NULL AND album_id IS NULL))
);
CREATE UNIQUE INDEX idx_favorites_user_album
    ON favorites(user_id, album_id) WHERE album_id IS NOT NULL;
CREATE UNIQUE INDEX idx_favorites_user_title
    ON favorites(user_id, title_id) WHERE title_id IS NOT NULL;
CREATE INDEX idx_favorites_album ON favorites(album_id);
CREATE INDEX idx_favorites_title ON favorites(title_id);
