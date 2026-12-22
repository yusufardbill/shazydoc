---
template: spec-recon
---
# Recon: Project name

**Date:** YYYY-MM-DD
**Looked at:** _repos, schemas, API sandboxes, dashboards_

## Existing systems

| System | What it holds | How we access it | Owner |
| --- | --- | --- | --- |
| _name_ | _data or function_ | _API, database, file export_ | _team or person_ |

## Domain model

_How the main things relate, from top to bottom, e.g. Site → Asset → Part → ERP code. Use the names the team uses._

## Data quirks

- _Noise to filter, missing or late values, how "no event yet" is encoded, units, time zones._

## Integration limits

- **Rate limits:** _requests per minute, and what happens past it._
- **Idempotency:** _how duplicates are detected, or that they aren't._
- **Auth and permissions:** _what our access allows and what needs approval._

## Environment

- _Languages, frameworks, services and the names of the env vars they need. Never write secret values here._

## Risks found

- _Anything that could change the BRD or the plan._
