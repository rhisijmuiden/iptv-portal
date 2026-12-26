package store

import (
	"context"
	"slices"
	"sync"
)

// settingsCache keeps the settings in memory: nearly every request reads
// them, and they only change through the methods of Store, which call
// forget.
type settingsCache struct {
	mu    sync.Mutex
	gen   uint64 // raised by forget
	valid bool
	value Settings
}

func (c *settingsCache) get() (Settings, uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.value, c.gen, c.valid
}

// put stores what was read at generation gen, unless forget was called
// since.
func (c *settingsCache) put(st Settings, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen == gen {
		c.value, c.valid = st, true
	}
}

func (c *settingsCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.valid = false
}

// clone copies the slices of the settings, so callers can change their
// copy without touching the cached one.
func (st Settings) clone() Settings {
	st.EPGURLs = slices.Clone(st.EPGURLs)
	st.TrustedProxies = slices.Clone(st.TrustedProxies)
	st.SSO.AllowedGroups = slices.Clone(st.SSO.AllowedGroups)
	return st
}

// Settings returns the current settings, falling back to defaults.
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	st, gen, ok := s.settings.get()
	if ok {
		return st.clone(), nil
	}
	st, err := s.readSettings(ctx)
	if err != nil {
		return st, err
	}
	s.settings.put(st.clone(), gen)
	return st, nil
}
