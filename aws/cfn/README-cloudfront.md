# The CloudFront distribution

`cloudfront.yaml` is woogles.io's distribution (E2FYSPAB7W8UDX), in the stack
`woogles-cloudfront` (us-east-2). The distribution goes back to 2020 and was
changed by hand for years; it was imported into this stack from its live
config. Change it here, never in the console: a change made by hand is
undone by the next update of the stack.

Not in the stack: the DNS records for woogles.io and www.woogles.io (Route
53 aliases to the distribution's domain name, which never changes), the
CloudFront function `woogles-page-gate` (its code carries a key: see
`../cloudfront-functions/README.md`), the certificate, the logging bucket.

## Changing it

Through a change set, read before it runs:

```bash
export AWS_PROFILE=woogles-prod
aws cloudformation create-change-set --stack-name woogles-cloudfront \
  --change-set-name <what-it-does> --template-body file://cloudfront.yaml \
  --parameters ParameterKey=OriginVerifySecret,UsePreviousValue=true
aws cloudformation describe-change-set --stack-name woogles-cloudfront \
  --change-set-name <what-it-does> --include-property-values
aws cloudformation execute-change-set --stack-name woogles-cloudfront \
  --change-set-name <what-it-does>
aws cloudformation wait stack-update-complete --stack-name woogles-cloudfront
```

- The change set names what changes, but for the distribution only as
  "DistributionConfig, Modify": the template's diff is the change. Before
  running it, compare the live config with the template as it was (they
  should be the same, so the update changes only what the diff does):
  `aws cloudfront get-distribution-config --id E2FYSPAB7W8UDX`.
- `OriginVerifySecret` is the `X-Origin-Verify` header CloudFront sends the
  backend, which checks it. Always `UsePreviousValue=true`, unless changing
  it on both sides.
- `Replacement: True` on the distribution would mean a new distribution
  with a new domain name: never run that one. (The replace policy,
  Retain, keeps the old one, but DNS would still point at it.)
- An update takes a few minutes to reach the edge locations; the old config
  serves until then.
- If an update fails, CloudFormation rolls it back by itself. To undo one
  that went through, revert the template and update again.

## Checking it

- `aws cloudformation detect-stack-drift --stack-name woogles-cloudfront`,
  then `describe-stack-resource-drifts`: `IN_SYNC` means the distribution is
  as the template says. Something changed by hand shows as drift: put it in
  the template (or undo it) before the next update.
- After an update, every kind of request the site serves still answers as
  before: the home page and www, http's redirect, a page the app routes
  (`/broadcasts/x`: index.html), `/game/*` and `/profile/*` (the page gate), `/api/`,
  `/ws`, `/wasm/2026/`.
- What is missing is a 404: `/static/nope.js` from the bucket, `/api/nope`
  from the API, with the API's own message.
- `/game/*`, `/profile/*` and `/anno/*` get index.html from
  `woogles-page-gate`, the other pages from `woogles-app-pages` (in the
  template). A page-gate that doesn't do so must never be published: those
  pages would be 404s.

## Bringing in a resource made by hand

How the distribution got here, for anything else made in the console:

1. If another stack owns it, give it `DeletionPolicy: Retain` there (an
   update whose change set shows only that), then take it out of that
   stack, or delete that stack: the resource stays, `DELETE_SKIPPED`.
2. Write its template from its live config. Every value set on it goes in,
   secrets as `NoEcho` parameters; the import itself changes nothing, but
   the first update after it applies the template as written.
3. An import change set, `create-change-set --change-set-type IMPORT`,
   with `--resources-to-import` naming its type, logical id and identifier,
   `DeletionPolicy` on the resource, and no other changes (no new
   resources, no outputs).
4. Drift detection: `IN_SYNC` before the first update.
