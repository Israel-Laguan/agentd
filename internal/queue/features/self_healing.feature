Feature: Self-Healing Ladder
  Goal: Retry a failing task, then try a stronger agent and a split, before human handoff.

  Scenario: First failures are retried
    Given a task that has failed 1 time with self-healing enabled
    When the worker applies the healing ladder for retry 1
    Then the healing action should be "retry" with step "retry"

  Scenario: The configured stronger agent gets one attempt
    Given a task that has failed 3 times with self-healing enabled
    When the worker applies the healing ladder for retry 3
    Then the healing action should be "upgrade" with step "upgrade_model"

  Scenario: Split escalation triggers task breakdown
    Given a task that has failed 4 times with self-healing enabled
    When the worker applies the healing ladder for retry 4
    Then the healing action should be "split" with step "split_task"

  Scenario: Healing exhaustion creates HUMAN handoff
    Given a task that has failed 5 times with self-healing enabled
    When the worker applies the healing ladder for retry 5
    Then the healing action should be "human" with step "human_handoff"
