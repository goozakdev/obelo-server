package api

import "time"

// SetEventsRecheckEveryForTest shortens the /events re-authentication interval so
// a test can observe the backstop without waiting out the production period. It
// returns the func that restores the previous value.
func SetEventsRecheckEveryForTest(d time.Duration) (restore func()) {
	prev := eventsRecheckEvery
	eventsRecheckEvery = d
	return func() { eventsRecheckEvery = prev }
}
