---
template: spec-srd
---
# SRD: Project name

**Owner:** Name
**Status:** Draft
**BRD:** _link the BRD note with [[_

## Traceability

| BRD ID | System ID | Technical capability | How it is verified |
| --- | --- | --- | --- |
| REQ-01 | SYS-01 | _capability_ | _test or check_ |

## Stack

- **Backend:** _language, framework, storage._
- **Frontend:** _how the UI is built._
- **Integrations:** _external systems, and the mock used in development._

## Functional specs

### SYS-01: Name

- **Input:** _what comes in, with fields._
- **Rule:** _the business or domain logic, exact enough to code and test._
- **Output:** _what comes out, and where it goes._

## Data model

| Entity | Fields | Notes |
| --- | --- | --- |
| _Entity_ | `id`, `status`, ... | _keys, constraints_ |

## API

- `POST /api/...`: _request and response, or link an API contract note._

## Security, limits and audit

- **Auth:** _who can call what._
- **Rate limits and retries:** _caps, back-off, when to stop retrying._
- **Idempotency:** _the deduplication key._
- **Audit:** _what is logged, and that the log can't be edited._

## Diagrams

```mermaid
flowchart LR
  User --> API --> Store[(Database)]
```
