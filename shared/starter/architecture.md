---
status: verified
ai_safe: true
roles: [backend, frontend]
last_verified: {{today}}
---
# Loanshelf architecture and schema

> [!NOTE]
> Example for a made-up project. Replace the parts, diagram and tables with yours.

## Overview

One web app talks to one API. The API owns every rule and is the only part that touches the database.

```mermaid
flowchart LR
  Web[Web app] --> API
  API --> DB[(PostgreSQL)]
  API --> Queue[Job queue]
  Queue --> Mail[Email reminders]
```

## Borrowing a tool

1. The web app sends the tool and the return date to the API.
2. The API checks that the tool is free, then saves the loan in one transaction.
3. A job sends a reminder the day before the return date.

## Schema

| Table | Holds | Key columns |
| --- | --- | --- |
| `members` | People who can borrow | `id`, `name` |
| `tools` | Things to borrow | `id`, `owner_id`, `name` |
| `loans` | Who has what, until when | `id`, `tool_id`, `member_id`, `due_on`, `returned_at` |

<!-- role:backend-only -->
> [!IMPORTANT]
> A partial unique index on `loans (tool_id)` where `returned_at` is null stops two people from borrowing the same tool. Don't replace it with a check in code.
<!-- /role:backend-only -->

The endpoints are in the [Loanshelf API contract](note:{{api}}).

#starter
