---
status: verified
ai_safe: true
roles: [backend, frontend, marketing]
last_verified: {{today}}
---
# AGENTS.md

> [!NOTE]
> Example for a made-up project, Loanshelf. Replace it with your own rules.

Working rules for people and AI agents on Loanshelf, an app for borrowing tools from neighbors. If your AI tool reads `CLAUDE.md`, keep one line there that points to this file.

## Before you start

- Read the documents below for the part you will change.
- Trust only documents with status `verified`. If one disagrees with the code, report it instead of guessing.
- If the answer isn't in the documents, ask.

## Read first

- [Loanshelf API contract](note:{{api}}): endpoints, fields and errors

<!-- role:backend-only -->
## Backend rules

- [Loanshelf architecture and schema](note:{{architecture}}): parts, data flow and tables
- [Loanshelf tasks and handoff](note:{{tasks}}): what is in progress and what comes next
- Every schema change is a new migration. Never edit one that has shipped.
- Add a test that fails first, then the fix.
<!-- /role:backend-only -->

<!-- role:frontend-only -->
## Frontend rules

- [Loanshelf architecture and schema](note:{{architecture}}): parts, data flow and tables
- [Loanshelf tasks and handoff](note:{{tasks}}): what is in progress and what comes next
- Take field names and error codes from the API contract. Don't invent new ones.
- Every form works with only a keyboard.
<!-- /role:frontend-only -->

<!-- role:marketing-only -->
## Marketing rules

- Describe only what the API contract lists as available.
- Say "borrow", not "rent": no money changes hands.
<!-- /role:marketing-only -->

## Always ask a person first

- Deleting data or changing who can see it
- Adding a dependency
- Releasing to production

#starter
