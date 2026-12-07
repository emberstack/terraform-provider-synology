package kit

import "fmt"

// Problem is an error the provider found itself, such as a write DSM
// acknowledged but did not apply. Its message is written by the provider from
// fixed text and the names of objects, so it is shown as it is.
type Problem struct {
	What string
}

// Problemf returns a Problem with a formatted message. Pass names and numbers
// only, never a secret, a URL or DSM's reply body.
func Problemf(format string, args ...any) *Problem {
	return &Problem{What: fmt.Sprintf(format, args...)}
}

func (p *Problem) Error() string { return p.What }

// SafeError marks the message as free of secrets.
func (p *Problem) SafeError() {}
