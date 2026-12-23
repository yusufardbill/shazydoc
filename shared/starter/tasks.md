---
status: draft
---
# Loanshelf tasks and handoff

> [!NOTE]
> Example for a made-up project. This note is a draft on purpose: with **Verified docs only** on, the AI Context Pack leaves it out.

## Now

- [x] Borrow a tool
- [ ] Reminder the day before a loan is due
- [ ] Extend a loan

## Handoff

**Done:** borrowing works from form to database, with tests.

**In progress:** the reminder job runs, but it still sends twice after a restart.

**Next step:** save when a reminder was sent, and skip loans that already have one.

```diff
-sendReminder(loan)
+if (!loan.reminded_at) sendReminder(loan)
```

## Open questions

- Can a member extend a loan when someone else is waiting?

Rules for this project are in [AGENTS.md](note:{{agents}}).

#starter
