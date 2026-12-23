---
status: verified
ai_safe: true
roles: [backend, frontend, marketing]
last_verified: {{today}}
---
# Loanshelf API contract

> [!NOTE]
> Example for a made-up project. Replace the endpoint with yours.

## What people can do

Members borrow a free tool for up to 14 days and get a reminder the day before it is due.

<!-- role:marketing-only -->
**Available now:** borrowing and reminders. **Not yet:** extending a loan, so don't mention it.
<!-- /role:marketing-only -->

<!-- role:frontend-only -->
**In the form:** disable the button while the request runs, and on `tool_taken` offer the next free date.
<!-- /role:frontend-only -->

## Borrow a tool

`POST /v1/loans`

| Field | Type | Required | Meaning |
| --- | --- | --- | --- |
| `tool_id` | string | yes | The tool to borrow |
| `due_on` | date | yes | Return date, at most 14 days from today |

```json
{ "tool_id": "tool_42", "due_on": "2030-05-14" }
```

`201 Created`

```json
{ "id": "loan_7", "tool_id": "tool_42", "due_on": "2030-05-14" }
```

| Status | Code | When |
| --- | --- | --- |
| 400 | `invalid_due_date` | The date is in the past or more than 14 days away |
| 404 | `tool_not_found` | There is no such tool |
| 409 | `tool_taken` | Someone else has it |

<!-- role:backend-only -->
**On the server:** `tool_taken` comes from the unique index on open loans, not from a read before the write.
<!-- /role:backend-only -->

#starter
