package operation

import (
	"bytes"
	"log"
	"strings"
	"unicode"
)

// longestLine is how many bytes of a line of a runner come into the log.
const longestLine = 1000

// jobOutput writes what a runner prints into the log, line by line, with the name
// of its slot in front. A job can decide what stands there. So no character of it
// can move the cursor or hide a line, and nothing of it looks like a line of the
// runner system itself.
type jobOutput struct {
	log  *log.Logger
	slot string
	// line is the begin of a line whose end has not come yet.
	line []byte
}

// Write takes a part of the output.
func (o *jobOutput) Write(part []byte) (int, error) {
	length := len(part)
	for {
		end := bytes.IndexByte(part, '\n')
		if end < 0 {
			o.add(part)
			return length, nil
		}
		o.add(part[:end])
		o.log.Printf("%s | %s", o.slot, strings.Map(visible, string(o.line)))
		o.line = o.line[:0]
		part = part[end+1:]
	}
}

// add adds to the line what still fits.
func (o *jobOutput) add(part []byte) {
	o.line = append(o.line, part[:min(len(part), longestLine-len(o.line))]...)
}

// visible replaces a character that does not show as itself.
func visible(r rune) rune {
	if unicode.IsPrint(r) {
		return r
	}
	return '?'
}
