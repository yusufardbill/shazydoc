---
template: api-contract
---
# API: Endpoint or service name

**Owner:** Team or name
**Version:** v1
**Status:** Draft

## Endpoint

`METHOD /path/{id}`

_What the endpoint does, in one sentence._

## Auth

_How callers authenticate, and which roles or scopes are allowed._

## Request

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| _field_ | string | yes | _meaning_ |

```json
{
  "field": "value"
}
```

## Response

`200 OK`

```json
{
  "id": "string"
}
```

## Errors

| Status | Code | When |
| --- | --- | --- |
| 400 | invalid_request | _a field is missing or wrong_ |
| 404 | not_found | _the resource doesn't exist_ |

## Notes

- _Rate limits, idempotency, pagination, versioning._
