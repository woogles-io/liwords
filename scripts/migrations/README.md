Data migration scripts.

`puzzles` moves puzzles from one lexicon edition to the next, for a lexicon
update. The other one-off migrations here ran years ago and were deleted;
they are in git history.

Run a script as a Fargate task from the API's image (it has to be built into
`deploy/build-and-tag.sh` and `deploy/Dockerfile-apiserver` first), with
`BINARY=<name> scripts/fargate/run-backfill-stats.sh`.
