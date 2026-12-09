package capture

import "strings"

type HTTPStatusCoder interface{ HTTPStatusCode() int }
type ConsoleInputError interface{ ConsoleInputError() bool }

// A nil Config.Filter uses both skips; an explicit value supplies both decisions.
type FilterConfig struct{ SkipConsoleInput, SkipCLIExperiment bool }

func (c *Collector) shouldSkip(event error, options Options) bool {
	cli := options.Request.Method == "" || strings.EqualFold(options.Request.Method, "CLI")
	if cli && c.filter.SkipCLIExperiment && options.CLIExperiment {
		return true
	}
	// error chains may branch through errors.Join; walk a bounded queue instead
	// of only the single Unwrap() error chain.
	queue := []error{event}
	for inspected := 0; len(queue) > 0 && inspected < 8; inspected++ {
		current := queue[0]
		queue = queue[1:]
		if current == nil {
			continue
		}
		if status, ok := current.(HTTPStatusCoder); ok {
			code := status.HTTPStatusCode()
			return code >= 100 && code <= 599 && code < 500
		}
		if cli && c.filter.SkipConsoleInput {
			if input, ok := current.(ConsoleInputError); ok && input.ConsoleInputError() {
				return true
			}
		}
		queue = append(queue, unwrap(current)...)
		if len(queue) > 32 {
			queue = queue[:32]
		}
	}
	return false
}
