package dsm

import (
	"sync"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// locks holds one mutex per client and key.
var locks sync.Map

type lockKey struct {
	c   *client.Client
	key string
}

// Serialize holds the in-process lock for key on client c until the returned
// function is called. Families use it for DSM objects that refuse or lose
// overlapping writes, and for setting groups two resources share; the key
// names what is locked, such as "SYNO.Core.Share" or "nfs". It serialises
// one provider process only.
func Serialize(c *client.Client, key string) (unlock func()) {
	mu, _ := locks.LoadOrStore(lockKey{c, key}, &sync.Mutex{})
	m := mu.(*sync.Mutex)
	m.Lock()

	return m.Unlock
}
