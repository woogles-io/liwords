-- Each player's rating, from when the game was made, for the live-game
-- listings (games.quickdata kept it, and is going away): the number, and
-- whether it was provisional (shown "1650?"). A number, so the listings can
-- sort and filter by it. The live games' are copied from their quickdata (a
-- few thousand rows); a game made by a server still on the old version gets
-- its from quickdata on its next save.
SET lock_timeout = '5s';
ALTER TABLE ongoing_games
    ADD COLUMN player0_rating smallint,
    ADD COLUMN player0_provisional boolean,
    ADD COLUMN player1_rating smallint,
    ADD COLUMN player1_provisional boolean;
UPDATE ongoing_games o
   SET player0_rating = substring(g.quickdata->'pi'->0->>'rating' FROM '^-?[0-9]+')::smallint,
       player0_provisional = (g.quickdata->'pi'->0->>'rating') LIKE '%?',
       player1_rating = substring(g.quickdata->'pi'->1->>'rating' FROM '^-?[0-9]+')::smallint,
       player1_provisional = (g.quickdata->'pi'->1->>'rating') LIKE '%?'
  FROM games g
 WHERE g.uuid = o.game_uuid;
