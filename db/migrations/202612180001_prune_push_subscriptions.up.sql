-- Keeps each user's 10 most recently refreshed push subscriptions, and only
-- those refreshed within 60 days, as subscribing now does
-- (PruneUserPushSubscriptions). A browser that clears its site data makes a
-- new subscription on each visit, and its push service keeps accepting the
-- old ones: some users had hundreds, all pushed to.
DELETE FROM push_subscriptions
 WHERE updated_at <= now() - interval '60 days'
    OR endpoint IN (
        SELECT endpoint FROM (
            SELECT endpoint,
                   row_number() OVER (PARTITION BY user_id
                                      ORDER BY updated_at DESC, endpoint DESC) AS n
              FROM push_subscriptions) ranked
         WHERE n > 10);
