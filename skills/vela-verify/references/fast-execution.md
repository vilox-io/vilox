# Fast deterministic execution

Use semantic selectors and bounded waits. Reuse a current observation only while
its App identity and geometry remain valid. Execute one action at a time, inspect
the returned observation, and stop on ambiguity or unknown outcome. Do not replace
required navigation with coordinate guessing or replay a failed transport call.
