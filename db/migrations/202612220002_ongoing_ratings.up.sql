-- Each player's rating as the game shows it (a display string: "1650", or
-- "1650?" while provisional), from when the game was made, for the live-game
-- listings: games.quickdata kept it, and is going away. The live games' are
-- copied from their quickdata (a few thousand rows); a game made by a server
-- still on the old version gets its from quickdata on its next save.
SET lock_timeout = '5s';
ALTER TABLE ongoing_games
    ADD COLUMN player0_rating text,
    ADD COLUMN player1_rating text;
UPDATE ongoing_games o
   SET player0_rating = NULLIF(g.quickdata->'pi'->0->>'rating', ''),
       player1_rating = NULLIF(g.quickdata->'pi'->1->>'rating', '')
  FROM games g
 WHERE g.uuid = o.game_uuid;
