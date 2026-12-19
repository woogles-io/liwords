-- name: UpsertPushSubscription :execrows
-- Subscribing an endpoint again moves it to this user, with its new keys.
INSERT INTO push_subscriptions (endpoint, user_id, p256dh, auth)
SELECT @endpoint::text, u.id, @p256dh::text, @auth::text FROM users u WHERE u.uuid = @user_uuid
ON CONFLICT (endpoint) DO UPDATE
   SET user_id = EXCLUDED.user_id,
       p256dh = EXCLUDED.p256dh,
       auth = EXCLUDED.auth,
       updated_at = now();

-- name: GetPushSubscriptions :many
-- The subscriptions a push goes to: the user's most recently refreshed, and
-- only those refreshed lately. A browser refreshes its own on every visit,
-- so any other is one it has lost (see PruneUserPushSubscriptions).
SELECT ps.endpoint, ps.p256dh, ps.auth
  FROM push_subscriptions ps
  JOIN users u ON u.id = ps.user_id
 WHERE u.uuid = @user_uuid
   AND ps.updated_at > now() - make_interval(days => @max_age_days::int)
 ORDER BY ps.updated_at DESC, ps.endpoint DESC
 LIMIT @max_devices::int;

-- name: PruneUserPushSubscriptions :execrows
-- Keeps a user's @keep most recently refreshed subscriptions, and only those
-- refreshed within @max_age_days. A browser that clears its site data (as
-- Firefox can on closing) makes a new subscription on each visit, and its
-- push service keeps accepting pushes to the old ones, so they would never
-- be refused and deleted: some users had hundreds.
DELETE FROM push_subscriptions ps
 USING users u
 WHERE u.id = ps.user_id
   AND u.uuid = @user_uuid
   AND (ps.updated_at <= now() - make_interval(days => @max_age_days::int)
        OR ps.endpoint NOT IN (
            SELECT p2.endpoint FROM push_subscriptions p2
             WHERE p2.user_id = u.id
             ORDER BY p2.updated_at DESC, p2.endpoint DESC
             LIMIT @keep::int));

-- name: DeleteUserPushSubscription :execrows
DELETE FROM push_subscriptions
 WHERE endpoint = @endpoint
   AND user_id = (SELECT u.id FROM users u WHERE u.uuid = @user_uuid);

-- name: DeletePushSubscription :exec
DELETE FROM push_subscriptions WHERE endpoint = @endpoint;
