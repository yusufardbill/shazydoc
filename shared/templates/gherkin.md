---
template: gherkin
---
# Feature: Feature name

_One or two sentences on the behavior this feature covers and who it is for._

```gherkin
Feature: Feature name
  As a <role>
  I want <capability>
  So that <benefit>

  Background:
    Given <shared starting state>

  Scenario: <happy path>
    Given <starting state>
    When <action>
    Then <expected result>

  Scenario: <edge case or failure>
    Given <starting state>
    When <action>
    Then <expected result>

  Scenario Outline: <rule checked with several inputs>
    Given <starting state with "<input>">
    When <action>
    Then <result is "<output>">

    Examples:
      | input | output |
      | a     | b      |
```

## Notes

- _Assumptions, test data, or links to related notes._
