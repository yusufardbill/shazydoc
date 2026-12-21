---
template: hla
---
# HLA: System name

**Owner:** Name
**Status:** Draft

## Overview

_What the system does, in a few sentences, and the main problem it solves._

## Components

| Component | Responsibility | Tech |
| --- | --- | --- |
| _name_ | _what it owns_ | _language, store, service_ |

## Architecture diagram

```mermaid
flowchart LR
  Client --> API
  API --> DB[(Database)]
```

## Data flow

1. _Step by step, how a main request moves through the system._

## Integrations

- **External system:** _what we send or receive, and how (API, queue, file)._

## Non-functional requirements

- **Availability:** _target_
- **Performance:** _target_
- **Security:** _auth, data protection, audit_

## Risks and open questions

- _Risk or question, and how we will handle it._
