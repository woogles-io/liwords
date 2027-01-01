The generator lists each turn's moves, and plays its bot-vs-bot games, with
Macondo's engine (macondo-zig): `MACONDO_ZIG_ENGINE`, or `macondo-zig` beside
the program (as in the image). Build it with
`deploy/build-macondo-engine.sh <folder>` (it needs Zig, the version Macondo's
`zigcore/build.zig.zon` names). It reads the word graphs and leaves under
`MACONDO_DATA_PATH` (`lexica/gaddag/[<MACONDO_KWG_PATH_PREFIX>/]<lexicon>.kwg`
and `.klv2`) and downloads nothing.

Which games to use comes from the stats database (`CLICKHOUSE_ADDR`, as
`CLICKHOUSE_READER_USER`): rated games without phonies, in random order.
Players' games are read from their S3 copies, in `GAMEHISTORY_UPLOAD_BUCKET`: a
finished game's turns are kept nowhere else.

The API starts this task every Monday for each lexicon in
`WEEKLY_PUZZLE_LEXICA`, on the games that ended in the last 7 days; what each one asks for is in
`pkg/puzzles/weekly.go`.

To run this script with Docker, cd up to the main `liwords` directory and run:

```
docker compose run --rm -w /opt/program/cmd/puzzlegen app go run . '{"bot_vs_bot":true,"lexicon":"NWL20","letter_distribution":"english","sql_offset":0,"game_consideration_limit":1000000,"game_creation_limit":200,"request":{"buckets":[{"size":25,"includes":["EQUITY","CEL_ONLY","NON_BINGO"],"excludes":[]},{"size":25,"includes":["EQUITY","BINGO"]},{"size":25,"includes":["EQUITY","NON_BINGO"]},{"size":25,"includes":["EQUITY","BINGO","CEL_ONLY"]}]}}'
```

See the PuzzleGenerationJobRequest in puzzle_service.proto for example format of the JSON.

```
docker compose run --rm -w /opt/program/cmd/puzzlegen app go run . '{"bot_vs_bot":false,"lexicon":"CSW21","letter_distribution":"english","start_date":"2027-01-01","game_consideration_limit":20,"request":{"buckets":[{"size":5, "includes":["EQUITY"]}]}}'
```