package tools

import "errors"

// ErrRecoverable marks a tool error the agent can fix by changing its next
// call: an invalid enum value, an unknown identifier, too many requested
// files, and similar semantic refusals. The orchestrator feeds the message
// back as the tool response instead of treating it as a malformed argument,
// retrying the same call through the JSON corrector, and aborting the chain.
var ErrRecoverable = errors.New("recoverable tool error")
