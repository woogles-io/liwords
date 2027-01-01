# Explain service plan: Macondo's explanations on Woogles

Macondo's explainer turns a finished sim into a short explanation of why the
best play is best, written by a language model that looks facts up with tools
as it writes. In the desktop app the player's own key calls the model. On
Woogles (the Analysis Board, Macondo in the browser) there is no key to call
it with, and a key typed into a page is a key given away, so the browser
build has no explanations. This plan gives it explanations through Woogles'
backend, with Woogles' key.

## What the explainer needs

The explainer (`explainer/` in domino14/macondo, on agent-sdk-go) builds a set
of facts from three things, and its tools are lookups over those facts:

- **the game**, which the tools score plays on (Macondo's Go game code);
- **the sim's results**: its candidates and their statistics (`simstats`);
- **leave values** in the game's lexicon. The desktop app asks the engine;
  Go reads the same leave file (`equity.ReadKLV`, `LeaveValue`).

None of these needs the engine once the sim has run, so the service never
calls back to the browser: the browser sends them once, and the tools run on
the server, in microseconds, between model calls. The model has live tools,
as in the desktop app, not the precomputed lookups of `explain -prompt-out`
(which cover only the plays and leaves the prompt shows).

## The flow

1. The player sims a position on the Analysis Board and asks for an
   explanation.
2. The board sends `Explain` the game, the sim's results, and the comparison
   and read when there are any, as structured data: never a prompt.
3. liwords checks the player's login and allowance, and Woogles' budget with
   the model's provider (Limits, below).
4. The server rebuilds the game, checks that the candidates are plays of that
   position, builds the facts and runs the explainer: the model asks for
   lookups, the tools answer from the facts, until it writes its explanation.
5. The answer streams back as it is written.

Because the server builds the prompt from structured data with Macondo's own
code, the endpoint can only explain sims: there is no free text in it to turn
into a general chatbot (player names, the only strings, are cut short, and can
be replaced by "you" and "your opponent"). Made-up sim results mislead only
the player who sent them.

## The API

A server-streaming Connect RPC, so the browser shows the explanation as it is
written:

```proto
service ExplainService {
  rpc Explain(ExplainRequest) returns (stream ExplainEvent);
}

message ExplainRequest {
  macondo.GameHistory history = 1;  // the game, up to the position
  bytes sim = 2;                    // the candidates and simstats, as JSON
  string compare = 3;               // a play to compare with, if any
  bytes read = 4;                   // the inference the sim ran with, if any
}

message ExplainEvent {
  oneof event {
    string lookup = 1;   // a tool call, shown as progress ("the leave ERS")
    string text = 2;     // the next piece of the explanation
    Done done = 3;       // the end: the model, and the requests it took
    string error = 4;
  }
}
```

The lookups double as keepalives: a model can think for a while before its
first words, longer than a load balancer's idle timeout (60 s by default on
AWS), and a lookup event resets it. The request is capped in size; the sim's
results are expected in the tens to hundreds of KB, to be measured.

## Where it runs

Waiting on the model is most of an explanation's time, so it runs where
waiting costs nothing: in a server that runs anyway, where a goroutine waiting
on the network takes no CPU. (Lambda bills the wait; a Fargate service of its
own bills even when no one explains.) That server is the API:

- Auth, accounts and limits are there, and the stream goes straight to the
  browser.
- It needs a liwords on a Macondo that has the explainer: one past the
  branch off v0.13.5 liwords has pinned.
- agent-sdk-go and the providers' SDKs come into the API binary; a build tag
  can keep only the OpenAI-compatible client OpenRouter needs.
- It needs the lexica's leave files beside the word graphs, a few MB each.
- A cap on concurrent explanations protects the API.

## The model

- **OpenRouter**, with a Woogles key, OpenAI-compatible (the explainer's
  `openrouter` provider).
- **Nemotron 3 Ultra, free** (`nvidia/nemotron-3-ultra-550b-a55b:free`),
  named exactly. Not OpenRouter's "any free model" router, which picks
  rate-limited models that fail.
- Free routes can change or go without notice. When it fails or the budget is
  spent: a configured fallback (a paid model) or none, with a clear message.
- What the free route's provider may do with prompts: check OpenRouter's
  settings for it before launch. Replacing the players' names keeps them out
  of the prompt either way.

## Limits

OpenRouter's free models allow an account 20 requests a minute, and 50 a day
until it has bought $10 of credits, 1,000 a day after (its FAQ). One Woogles
key means every player shares those. An explanation takes one request per
round of tool calls, capped by the explainer's rounds limit, so the measured
average decides how many explanations a day the budget holds.

- **Woogles' budget**: model requests counted in Valkey with the `ratelimit`
  package's token buckets, per minute and per day, below OpenRouter's.
- **Each player's allowance**: explanations per day, as computer analysis
  requests are counted (`pkg/analysis`: regular players and volunteers), and
  more for paid tiers (`integrations.Tier`, as `pkg/entitlements` does for
  BestBot games). Logged-in players only.
- When either runs out, the board says so and when it resets.

## In Macondo

- The browser build's `GameService.Explain` sends the input to the service
  instead of running the explainer: its Go side has the game and the sim. The
  frontend's explanation panel shows the stream (lookups as progress, then the
  text).
- The explainer gets a way to take its input as data (JSON for the sim's
  results, a leave file for leave values), with a test that the leave file's
  values are the engine's.
- The desktop app keeps the player's own providers; signing in to Woogles
  could give it this service too.

## Later

- **The player's own key**, without Woogles keeping it: OpenRouter's OAuth
  (PKCE) gives the browser a key on the player's own account, which they can
  revoke and cap; the browser sends it with each request, and the service uses
  it for that request only. A pasted key from another provider can work the
  same way.
- Explanations of the computer analysis's turns, whose sims are stored: those
  can be cached, since every viewer asks about the same sim.

## Open questions

- The players' allowances, and the fallback model, if any.
- How many requests an explanation takes on average (measure before setting
  the budget).
