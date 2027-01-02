// Package surveillancestation holds the resources of Surveillance Station.
package surveillancestation

import "time"

// readBackBudget bounds how long a read-back waits for Surveillance Station
// to show a camera write.
const readBackBudget = 60 * time.Second
