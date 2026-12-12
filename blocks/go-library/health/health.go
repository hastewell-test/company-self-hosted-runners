package health

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

const timeBeforeAProblemCounts = 90 * time.Second

var oneLine = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

type Problem struct {
	Since   time.Time
	Message string
}

func Counts(since, now time.Time) bool {
	return now.Sub(since) >= timeBeforeAProblemCounts
}

func (p Problem) Line() string {
	return p.Since.UTC().Format(time.RFC3339) + " " + oneLine.Replace(p.Message)
}

func ParseLine(line string) (Problem, bool) {
	sinceText, message, found := strings.Cut(line, " ")
	if !found || message == "" {
		return Problem{}, false
	}
	since, err := time.Parse(time.RFC3339, sinceText)
	if err != nil {
		return Problem{}, false
	}
	return Problem{Since: since, Message: message}, true
}

func Lines(problems []Problem) string {
	sorted := slices.SortedFunc(slices.Values(problems), func(a, b Problem) int {
		return cmp.Or(a.Since.Compare(b.Since), strings.Compare(a.Message, b.Message))
	})
	var lines strings.Builder
	for _, problem := range sorted {
		fmt.Fprintln(&lines, problem.Line())
	}
	return lines.String()
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
