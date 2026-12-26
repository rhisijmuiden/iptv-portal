package store

import (
	"context"
	"slices"
	"sync"
)

// settingsCache keeps the settings in memory: nearly every request reads
// them. The methods of Store that write them call forget; changes from
// another process (the CLI) raise player_version, which is checked on
// every read.
type settingsCache struct {
	mu      sync.Mutex
	gen     uint64 // raised by forget
	valid   bool
	version int64 // player_version the value was read at
	value   Settings
}

func (c *settingsCache) get(version int64) (Settings, uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.value, c.gen, c.valid && c.version == version
}

// put stores what was read at generation gen and version, unless forget
// was called since.
func (c *settingsCache) put(st Settings, gen uint64, version int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen == gen {
		c.value, c.valid, c.version = st, true, version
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
	version, err := s.playerVersion(ctx)
	if err != nil {
		return Settings{}, err
	}
	st, gen, ok := s.settings.get(version)
	if ok {
		return st.clone(), nil
	}
	st, err = s.readSettings(ctx)
	if err != nil {
		return st, err
	}
	s.settings.put(st.clone(), gen, version)
	return st, nil
}
