---
template: fe-integration
---
# Frontend: Feature or screen flow

**Owner:** Team or name
**API contract:** _link the backend API contract note, like [[API: Orders]]_
**Status:** Draft

## Flow

_What the user does, from the first screen to the last, in a few numbered steps._

1. _User opens the screen._
2. _User fills the form and submits._
3. _User sees the result._

## Screens and states

| Screen | Loading | Empty | Error | Success |
| --- | --- | --- | --- | --- |
| _Order list_ | _skeleton rows_ | _"No orders yet" and a New order button_ | _message and Retry_ | _the list_ |

## Endpoints per screen

| Screen | Action | Endpoint | When it's called |
| --- | --- | --- | --- |
| _Order list_ | _load_ | `GET /orders` | _on open and on pull to refresh_ |
| _New order_ | _submit_ | `POST /orders` | _on Save_ |

## Field mapping

| UI field | API field | Format or rule |
| --- | --- | --- |
| _Total_ | `total_amount` | _integer cents, shown as currency_ |
| _Created_ | `created_at` | _ISO time, shown in the user's time zone_ |

## Error handling

| Status | Code | What the user sees | Retry? |
| --- | --- | --- | --- |
| 400 | invalid_request | _the field message next to the field_ | no |
| 401 | unauthorized | _sent to sign in, then back here_ | after sign-in |
| 500 | internal | _"Something went wrong" and Retry_ | yes |

## Client validation

| Field | Rule | Message |
| --- | --- | --- |
| _Email_ | _required, valid email_ | _"Enter a valid email"_ |

_Say which rules the server also checks; the server is the source of truth._

## Open questions

- _Anything the API contract doesn't answer yet, and who answers it._
