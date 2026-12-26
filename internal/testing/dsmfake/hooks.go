package dsmfake

// readHook changes DSM's state right before a read answers, as someone working
// in DSM between Terraform's plan and its apply.
type readHook struct {
	key  string
	left int
	run  func()
}

// onRead runs change, holding f.mu, right before the nth read of key from now
// answers. Callers hold f.mu.
func (f *Fake) onRead(key string, nth int, change func()) {
	f.hooks = append(f.hooks, &readHook{key: key, left: nth, run: change})
}

// readHooks runs the hooks due at this read of key. Callers hold f.mu.
func (f *Fake) readHooks(key string) {
	for _, h := range f.hooks {
		if h.key != key || h.left <= 0 {
			continue
		}

		h.left--
		if h.left == 0 {
			h.run()
		}
	}
}
