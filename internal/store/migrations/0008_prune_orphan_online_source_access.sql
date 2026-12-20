-- Purge Online-source grant rows orphaned by pre-fix uninstalls so a different
-- Plugin later installed under the same id never inherits stale Member grants.
-- Disabled Plugins retain their plugins row and keep their grants.
DELETE FROM user_online_source_access
 WHERE source_id NOT IN (SELECT id FROM plugins);
