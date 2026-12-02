package hooks

// ToolErrorCodeSandboxUnavailable tags a fatal tool result whose command was
// refused because a required jail is unavailable (B-051/B-052). The worker
// fails such a task terminally instead of retrying it.
const ToolErrorCodeSandboxUnavailable = "SANDBOX_UNAVAILABLE"

// ToolErrorCodeNoProgress tags a loop stop after the same tool call returned
// the same result DefaultNoProgressRepeats times (B-081). Retrying would
// repeat the cycle, so the worker hands the task to a human instead.
const ToolErrorCodeNoProgress = "NO_PROGRESS"

// ToolErrorCodeUnverified tags a text-only finish the worker cannot verify, such
// as one with an unmet success criterion or open breakdown subtasks, so the
// worker sends the task to a human instead of marking it COMPLETED.
const ToolErrorCodeUnverified = "UNVERIFIED_COMPLETION"

// ToolErrorCodeUnverifiedCommand tags a text-only finish made right after a
// failed shell command (B-082). The model can fix the command, so the worker
// retries the task with the failure as feedback (T-055b gap 3).
const ToolErrorCodeUnverifiedCommand = "UNVERIFIED_COMMAND"
