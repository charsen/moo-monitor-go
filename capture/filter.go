package capture

import "strings"

type HTTPStatusCoder interface{ HTTPStatusCode() int }
type ConsoleInputError interface{ ConsoleInputError() bool }

// A nil Config.Filter uses both skips; an explicit value supplies both decisions.
type FilterConfig struct{ SkipConsoleInput, SkipCLIExperiment bool }

const maxFilterCauses = 64

func (c *Collector) shouldSkip(event error, options Options) bool {
	cli := options.Request.Method == "" || strings.EqualFold(options.Request.Method, "CLI")
	if cli && c.filter.SkipCLIExperiment && options.CLIExperiment {
		return true
	}
	if event == nil {
		return false
	}
	// errors.Join may branch into multiple children. Scan all reachable causes
	// within a bounded budget before deciding so the result cannot depend on join
	// order: any 5xx wins capture, and only a chain without 5xx may be skipped.
	queue := []error{event}
	sawClientError, sawServerError, sawConsoleInput := false, false, false
	for inspected := 0; len(queue) > 0 && inspected < maxFilterCauses; inspected++ {
		current := queue[0]
		queue = queue[1:]
		if current == nil {
			continue
		}
		if status, ok := current.(HTTPStatusCoder); ok {
			code := status.HTTPStatusCode()
			switch {
			case code >= 500 && code <= 599:
				sawServerError = true
			case code >= 400 && code <= 499:
				sawClientError = true
			}
		}
		if cli && c.filter.SkipConsoleInput {
			if input, ok := current.(ConsoleInputError); ok && input.ConsoleInputError() {
				sawConsoleInput = true
			}
		}
		children := filterCauses(current)
		if remaining := maxFilterCauses - len(queue); len(children) > remaining {
			children = children[:max(0, remaining)]
		}
		queue = append(queue, children...)
	}
	if sawServerError {
		return false
	}
	return sawClientError || sawConsoleInput
}

// filterCauses exposes all direct children. capture.unwrap intentionally caps
// exception history at three entries, which would hide a fourth joined cause
// from HTTP filtering, so the filter needs its own uncapped traversal.
func filterCauses(err error) []error {
	if single, ok := err.(interface{ Unwrap() error }); ok {
		if child := single.Unwrap(); child != nil {
			return []error{child}
		}
		return nil
	}
	if multiple, ok := err.(interface{ Unwrap() []error }); ok {
		return multiple.Unwrap()
	}
	return nil
}
