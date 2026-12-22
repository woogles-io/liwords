-- The last read of games.quickdata, before it stops being written: a live
-- game made by a server on the old version during the previous rollout has
-- its ratings only there, and gets them on its next save -- which a
-- correspondence game may not have for days. Copy them now. Every server
-- writes the columns by the time this runs.
UPDATE ongoing_games o
   SET player0_rating = substring(g.quickdata->'pi'->0->>'rating' FROM '^-?[0-9]+')::smallint,
       player0_provisional = (g.quickdata->'pi'->0->>'rating') LIKE '%?'
  FROM games g
 WHERE g.uuid = o.game_uuid AND o.player0_rating IS NULL;
UPDATE ongoing_games o
   SET player1_rating = substring(g.quickdata->'pi'->1->>'rating' FROM '^-?[0-9]+')::smallint,
       player1_provisional = (g.quickdata->'pi'->1->>'rating') LIKE '%?'
  FROM games g
 WHERE g.uuid = o.game_uuid AND o.player1_rating IS NULL;
